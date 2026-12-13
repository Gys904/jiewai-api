package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAuditEnvelopeResult(t *testing.T) {
	large := strings.Repeat("x", auditBodyLimit)
	for _, test := range []struct {
		name, body     string
		success, found bool
	}{
		{name: "success", body: `{"success":true}`, success: true, found: true},
		{name: "failed with nested flag", body: `{"data":{"success":true},"success":false}`, found: true},
		{name: "no top-level flag", body: `{"data":{"success":true}}`},
		{name: "large success", body: `{"message":"` + large + `","success":true,"time":0.1}`, success: true, found: true},
		{name: "large failure", body: `{"data":"` + large + `","success":false}`, found: true},
		{name: "large nested flag", body: `{"data":{"message":"` + large + `","success":true}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			success, found := auditEnvelopeResult([]byte(test.body))
			if success != test.success || found != test.found {
				t.Fatalf("got success=%v, found=%v", success, found)
			}
		})
	}
}

func TestAuditBodyProbePreservesRequest(t *testing.T) {
	large := strings.Repeat("x", auditBodyLimit)
	for _, test := range []struct {
		name, body string
		wantID     int
	}{
		{name: "typed projection", body: `{"id":42,"key":"fixture"}`, wantID: 42},
		{name: "malformed JSON", body: `{"id":`},
		{name: "over limit", body: `{"id":42,"key":"` + large + `"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPut, "/api/admin/channel/", strings.NewReader(test.body))
			c.Request.ContentLength = -1
			observedID := 0
			probeAuditBody(c, func(value auditResourceID) { observedID = value.ID })
			if observedID != 0 {
				t.Fatal("audit probe ran before the handler read the body")
			}
			body, err := io.ReadAll(c.Request.Body)
			if err != nil || string(body) != test.body {
				t.Fatal("audit probe changed the request body")
			}
			if observedID != test.wantID {
				t.Fatalf("unexpected audit target ID %d", observedID)
			}
		})
	}
}
