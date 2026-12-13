package main

import (
	"context"
	"embed"
	"encoding/json"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	_ "github.com/joho/godotenv/autoload"

	"jiewai-api/common"
	"jiewai-api/common/client"
	"jiewai-api/common/config"
	"jiewai-api/common/i18n"
	"jiewai-api/common/logger"
	"jiewai-api/controller"
	"jiewai-api/internal/selfupdate"
	"jiewai-api/middleware"
	"jiewai-api/model"
	"jiewai-api/relay/adaptor/openai"
	"jiewai-api/router"
)

//go:embed web/build/jiewai
var buildFS embed.FS

//go:embed VERSION
var sourceVersion string

func main() {
	build := selfupdate.BuildInfo{Version: strings.TrimSpace(sourceVersion), Compatibility: selfupdate.Compatibility}
	if len(os.Args) == 2 && os.Args[1] == selfupdate.InfoFlag {
		if err := json.NewEncoder(os.Stdout).Encode(build); err != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(run(build))
}

func run(build selfupdate.BuildInfo) int {
	if common.Version == "" {
		common.Version = build.Version
	}
	controlled := selfupdate.ControlledStartup()
	if controlled {
		secret := os.Getenv("SESSION_SECRET")
		if fallback := os.Getenv(selfupdate.SessionSecretEnv); fallback != "" && (secret == "" || secret == "random_string") {
			_ = os.Setenv("SESSION_SECRET", fallback)
		}
	}
	common.Init()
	logger.SetupLogger()
	logger.SysLogf("%s %s started", config.DefaultSystemName, common.Version)

	if os.Getenv("GIN_MODE") != gin.DebugMode {
		gin.SetMode(gin.ReleaseMode)
	}
	if config.DebugEnabled {
		logger.SysLog("running in debug mode")
	}

	defer func() {
		if err := model.CloseDB(); err != nil {
			logger.SysError("failed to close database: " + err.Error())
		}
	}()
	var dbErr error
	if selfupdate.ReadOnlyStartup() {
		probe, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		dbErr = model.OpenExistingDatabases(probe)
		cancel()
	} else if dbErr = model.InitDatabases(); dbErr == nil {
		dbErr = model.CreateRootAccountIfNeed()
	}
	if dbErr != nil {
		logger.SysError("database init error: " + dbErr.Error())
		return 1
	}

	// Initialize dependencies before reporting readiness. No background writers
	// start here; option and channel cache initialization only read the database.
	if err := common.InitRedisClient(); err != nil {
		logger.SysError("failed to initialize Redis: " + err.Error())
		return 1
	}
	if config.MemoryCacheEnabled {
		logger.SysLog("memory cache enabled")
		logger.SysLogf("sync frequency: %d seconds", config.SyncFrequency)
	}
	if controlled {
		probe, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := model.InitOptionMapForStartup(probe)
		if err == nil && config.MemoryCacheEnabled {
			err = model.LoadChannelCache(probe)
		}
		cancel()
		if err != nil {
			logger.SysErrorf("startup readiness check failed: %v", err)
			return 1
		}
	} else {
		model.InitOptionMap()
		if config.MemoryCacheEnabled {
			model.InitChannelCache()
		}
	}
	channelTestSetting := os.Getenv("CHANNEL_TEST_FREQUENCY")
	var channelTestFrequency int
	if channelTestSetting != "" {
		var err error
		channelTestFrequency, err = strconv.Atoi(channelTestSetting)
		if err != nil {
			logger.SysError("failed to parse CHANNEL_TEST_FREQUENCY: " + err.Error())
			return 1
		}
	}
	if config.EnableMetric {
		logger.SysLog("metric enabled, will disable channel if too much request failed")
	}
	openai.InitTokenEncoders()
	client.Init()

	// Initialize i18n
	if err := i18n.Init(); err != nil {
		logger.SysError("failed to initialize i18n: " + err.Error())
		return 1
	}

	// Initialize HTTP server
	server := gin.New()
	server.Use(middleware.Recovery())
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.Language())
	middleware.SetUpLogger(server)
	// Initialize session store
	store := cookie.NewStore([]byte(config.SessionSecret))
	server.Use(sessions.Sessions("session", store))

	router.SetRouter(server, buildFS)
	port := os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}
	lifecycle := serverLifecycle{
		recoverCharges: model.RecoverRelayCharges,
		activate: func() restartManager {
			if config.IsMasterNode {
				go model.RunLogRetention()
			}
			go model.SyncOptions(config.SyncFrequency)
			if config.MemoryCacheEnabled {
				go model.SyncChannelCache(config.SyncFrequency)
			}
			if channelTestSetting != "" {
				go controller.AutomaticallyTestChannels(channelTestFrequency)
			}
			// Admission can permit service without permitting later installs.
			dir := os.Getenv(selfupdate.StateDirEnv)
			if !controlled || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || os.Getenv(selfupdate.ModeEnv) != "1" || dir == "" {
				return nil
			}
			updates := selfupdate.NewManager(dir, build.Version)
			controller.SetOnlineUpdate(updates)
			return updates
		},
	}
	if controlled {
		lifecycle.waitForAdmission = func(ctx context.Context, port int) error {
			return selfupdate.WaitForAdmission(ctx, build, port)
		}
	}
	return serveHTTP(":"+port, server, lifecycle)
}
