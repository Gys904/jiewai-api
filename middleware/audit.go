package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"

	"jiewai-api/common/ctxkey"
	"jiewai-api/common/logger"
	"jiewai-api/model"
)

const (
	auditContextKey = "jiewai.audit_observation"
	auditBodyLimit  = 64 << 10
)

type auditIdentity struct {
	id   int
	name string
	role int
}

func auditUserIdentity(user *model.User) auditIdentity {
	return auditIdentity{id: user.Id, name: user.Username, role: user.Role}
}

type auditActorSource int

const (
	auditAuthenticated auditActorSource = iota
	auditLogin
	auditPasswordReset
)

type auditObservation struct {
	log            model.AuditLog
	actorSource    auditActorSource
	session        auditIdentity
	systemToken    auditIdentity
	systemTokenID  string
	subject        auditIdentity
	accountChanges []string
	writer         *auditResponseWriter
	onResponse     func([]byte)
	onFinish       func(success bool)
}

// Audit observes selected API routes and any recognized system-token use.
// Install it inside the API group after gzip and before auth and handlers.
func Audit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if model.LOG_DB == nil {
			c.Next()
			return
		}
		route := c.FullPath()
		spec := auditRoutes[auditRouteKey{c.Request.Method, route}]
		observation := &auditObservation{}
		c.Set(auditContextKey, observation)
		if spec.action != "" {
			observation.log = model.AuditLog{
				Category: spec.category, Action: spec.action, TargetType: spec.target,
				RootOnly: spec.rootOnly, Method: c.Request.Method, Route: route,
			}
			observation.session = auditSessionIdentity(c)
			observation.observeResponse(c)
			if spec.prepare != nil {
				spec.prepare(c, observation)
			}
		}

		completed := false
		defer func() {
			if observation.writer != nil {
				if c.Writer == observation.writer {
					c.Writer = observation.writer.ResponseWriter
				}
				observation.finish(c, completed)
			}
		}()
		c.Next()
		completed = true
	}
}

// authHelper calls this immediately after resolving a system token to its owner,
// so permission and status failures are observable as well as successful uses.
func noteAuditSystemToken(c *gin.Context, user *model.User, tokenID string) {
	if observation := getAuditObservation(c); observation != nil {
		observation.systemToken = auditUserIdentity(user)
		observation.systemTokenID = tokenID
		observation.observeResponse(c)
	}
}

// NoteOAuthAuditBind is called only after consuming a binding attempt for the current session.
func NoteOAuthAuditBind(c *gin.Context) {
	if observation := getAuditObservation(c); observation != nil && observation.actorSource == auditLogin {
		observation.log.Action = strings.TrimSuffix(observation.log.Action, "_login") + "_bind"
		observation.actorSource = auditAuthenticated
	}
}

// NoteOAuthAuditUser attributes the event once the callback has resolved a
// local user. Failed callbacks with no local identity remain anonymous.
func NoteOAuthAuditUser(c *gin.Context, user *model.User) {
	if observation := getAuditObservation(c); user != nil && user.Id > 0 && observation != nil && observation.actorSource == auditLogin {
		observation.setUserTarget(user)
	}
}

func getAuditObservation(c *gin.Context) *auditObservation {
	value, _ := c.Get(auditContextKey)
	observation, _ := value.(*auditObservation)
	return observation
}

func auditSessionIdentity(c *gin.Context) auditIdentity {
	value, _ := c.Get(sessions.DefaultKey)
	session, ok := value.(sessions.Session)
	if !ok {
		return auditIdentity{}
	}
	id, _ := session.Get(ctxkey.Id).(int)
	name, _ := session.Get(ctxkey.Username).(string)
	role, _ := session.Get(ctxkey.Role).(int)
	if name == "" {
		return auditIdentity{}
	}
	return auditIdentity{id: id, name: name, role: role}
}

func (a *auditObservation) setUserTarget(user *model.User) {
	if user != nil {
		a.subject = auditUserIdentity(user)
		a.log.TargetID = strconv.Itoa(user.Id)
		a.log.RootOnly = a.log.RootOnly || user.Role >= model.RoleRootUser
	}
}

func (a *auditObservation) actor(c *gin.Context, success bool) auditIdentity {
	switch a.actorSource {
	case auditLogin:
		if success {
			if a.subject.id > 0 {
				return a.subject
			}
			return auditSessionIdentity(c)
		}
		return auditIdentity{}
	case auditPasswordReset:
		if success {
			return a.subject
		}
		return auditIdentity{}
	}
	if a.systemToken.id > 0 {
		return a.systemToken
	}
	if id := c.GetInt(ctxkey.Id); id > 0 {
		return auditIdentity{id: id, name: c.GetString(ctxkey.Username), role: c.GetInt(ctxkey.Role)}
	}
	return a.session
}

func (a *auditObservation) finish(c *gin.Context, completed bool) {
	status := a.writer.Status()
	success := completed && status >= http.StatusOK && status < http.StatusMultipleChoices &&
		(a.writer.success || !a.writer.hasEnvelope && status != http.StatusOK)
	result := model.AuditResultFailed
	if success {
		result = model.AuditResultSuccess
	}
	if a.systemToken.id > 0 {
		recordAudit(c, &model.AuditLog{
			Category: model.AuditCategorySecurity, Action: "system_token_use", TargetType: "system_token", TargetID: a.systemTokenID,
			Method: c.Request.Method, Route: c.FullPath(), Result: result,
			ActorID: a.systemToken.id, Actor: a.systemToken.name, OwnerID: a.systemToken.id,
			RootOnly: a.systemToken.role >= model.RoleRootUser,
		})
	}
	// A rate limiter rejected the request before the audited action ran.
	if a.log.Action == "" || status == http.StatusTooManyRequests {
		return
	}
	if a.onFinish != nil {
		a.onFinish(success)
	}
	actor := a.actor(c, success)
	if actor.id <= 0 && a.actorSource == auditAuthenticated {
		return
	}
	log := &a.log
	log.ActorID, log.Actor = actor.id, actor.name
	log.Result = result
	log.RootOnly = log.RootOnly || actor.role >= model.RoleRootUser
	if actor.id > 0 && a.systemToken.id == 0 && !log.RootOnly {
		// Cover sessions created before a role promotion. Fail closed if the
		// actor's current role cannot be checked.
		user := auditUserByID(c, actor.id)
		log.RootOnly = user == nil || user.Role >= model.RoleRootUser
	}
	if log.Category == model.AuditCategorySecurity {
		log.OwnerID = a.subject.id
		if log.OwnerID == 0 {
			log.OwnerID = actor.id
		}
		if log.TargetType == "user" && log.TargetID == "" && log.OwnerID > 0 {
			log.TargetID = strconv.Itoa(log.OwnerID)
		}
	}
	if !success {
		log.Before, log.After = nil, nil
	}
	recordAudit(c, log)

	for _, action := range a.accountChanges {
		if !success || a.subject.id == 0 {
			break
		}
		recordAudit(c, &model.AuditLog{
			Category: model.AuditCategorySecurity, Action: action, Result: result,
			ActorID: log.ActorID, Actor: log.Actor, OwnerID: a.subject.id, RootOnly: log.RootOnly,
			TargetType: "user", TargetID: log.TargetID, Method: log.Method, Route: log.Route,
		})
	}
}

func recordAudit(c *gin.Context, log *model.AuditLog) {
	ctx := c.Request.Context()
	if err := model.RecordAuditLog(ctx, log); err != nil {
		logger.Error(ctx, "failed to store audit log")
	}
}

func (a *auditObservation) observeResponse(c *gin.Context) {
	if a.writer == nil {
		a.writer = &auditResponseWriter{ResponseWriter: c.Writer, observation: a}
		c.Writer = a.writer
	}
}

type auditResponseWriter struct {
	gin.ResponseWriter
	observation *auditObservation
	hasEnvelope bool
	success     bool
}

func (w *auditResponseWriter) Write(data []byte) (int, error) {
	// Gin's JSON renderer sends the serialized envelope as one Write. The
	// wrapper inspects the flag in place and holds no copy of the response.
	if !w.hasEnvelope && strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		w.success, w.hasEnvelope = auditEnvelopeResult(data)
		if w.success && len(data) <= auditBodyLimit && w.observation.onResponse != nil {
			w.observation.onResponse(data)
		}
	}
	return w.ResponseWriter.Write(data)
}

func auditEnvelopeResult(data []byte) (success, found bool) {
	var envelope struct {
		Success *bool `json:"success"`
	}
	if len(data) <= auditBodyLimit {
		if json.Unmarshal(data, &envelope) != nil {
			return false, false
		}
	} else {
		// Gin's standard encoder sorts map keys. For these API envelopes,
		// success is near the end even when the data or message is large.
		suffix := data[len(data)-auditBodyLimit:]
		start := bytes.LastIndex(suffix, []byte(`,"success":`))
		if start == -1 {
			return false, false
		}
		decoder := json.NewDecoder(io.MultiReader(strings.NewReader("{"), bytes.NewReader(suffix[start+1:])))
		// A nested success member leaves closing delimiters after the object.
		if decoder.Decode(&envelope) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF {
			return false, false
		}
	}
	if envelope.Success == nil {
		return false, false
	}
	return *envelope.Success, true
}

// probeAuditBody decodes a bounded typed projection on the first read by the
// actual handler. Auth and rate-limit checks run without reading the body.
func probeAuditBody[T any](c *gin.Context, observe func(T)) {
	if c.Request.Body == nil || c.Request.ContentLength > auditBodyLimit {
		return
	}
	c.Request.Body = &auditBody{
		ReadCloser: c.Request.Body,
		probe: func(reader io.Reader) {
			var value T
			if json.NewDecoder(reader).Decode(&value) == nil {
				observe(value)
			}
		},
	}
}

type auditBody struct {
	io.ReadCloser
	probe  func(io.Reader)
	reader io.Reader
}

func (body *auditBody) Read(data []byte) (int, error) {
	if body.reader == nil {
		var prefix bytes.Buffer
		body.probe(io.TeeReader(io.LimitReader(body.ReadCloser, auditBodyLimit), &prefix))
		body.reader = io.MultiReader(&prefix, body.ReadCloser)
		body.probe = nil
	}
	return body.reader.Read(data)
}

func auditResponseData[T any](data []byte) (T, bool) {
	var response struct {
		Data *T `json:"data"`
	}
	if json.Unmarshal(data, &response) == nil && response.Data != nil {
		return *response.Data, true
	}
	var empty T
	return empty, false
}
