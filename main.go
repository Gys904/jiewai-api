package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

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
	dir, readyFile := os.Getenv(selfupdate.StateDirEnv), os.Getenv(selfupdate.ReadyFileEnv)
	managed := runtime.GOOS == "linux" && runtime.GOARCH == "amd64" && os.Getenv(selfupdate.ModeEnv) == "1" && dir != ""
	if managed {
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

	if err := model.InitDatabases(); err != nil {
		logger.FatalLog("database init error: " + err.Error())
		return 1
	}
	if err := model.CreateRootAccountIfNeed(); err != nil {
		logger.FatalLog("database init error: " + err.Error())
		return 1
	}
	defer func() {
		err := model.CloseDB()
		if err != nil {
			logger.FatalLog("failed to close database: " + err.Error())
		}
	}()

	// Initialize Redis
	if err := common.InitRedisClient(); err != nil {
		logger.FatalLog("failed to initialize Redis: " + err.Error())
	}

	// Initialize options
	model.InitOptionMap()
	if config.IsMasterNode {
		go model.RunLogRetention()
	}
	if common.RedisEnabled {
		// for compatibility with old versions
		config.MemoryCacheEnabled = true
	}
	if config.MemoryCacheEnabled {
		logger.SysLog("memory cache enabled")
		logger.SysLog(fmt.Sprintf("sync frequency: %d seconds", config.SyncFrequency))
		model.InitChannelCache()
	}
	go model.SyncOptions(config.SyncFrequency)
	if config.MemoryCacheEnabled {
		go model.SyncChannelCache(config.SyncFrequency)
	}
	if os.Getenv("CHANNEL_TEST_FREQUENCY") != "" {
		frequency, err := strconv.Atoi(os.Getenv("CHANNEL_TEST_FREQUENCY"))
		if err != nil {
			logger.FatalLog("failed to parse CHANNEL_TEST_FREQUENCY: " + err.Error())
		}
		go controller.AutomaticallyTestChannels(frequency)
	}
	if config.EnableMetric {
		logger.SysLog("metric enabled, will disable channel if too much request failed")
	}
	openai.InitTokenEncoders()
	client.Init()

	// Initialize i18n
	if err := i18n.Init(); err != nil {
		logger.FatalLog("failed to initialize i18n: " + err.Error())
	}

	// Initialize HTTP server
	server := gin.New()
	server.Use(gin.Recovery())
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.Language())
	middleware.SetUpLogger(server)
	// Initialize session store
	store := cookie.NewStore([]byte(config.SessionSecret))
	server.Use(sessions.Sessions("session", store))

	var updates *selfupdate.Manager
	if managed {
		updates = selfupdate.NewManager(dir, build.Version)
		controller.SetOnlineUpdate(updates)
	}
	router.SetRouter(server, buildFS)
	port := os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}
	logger.SysLogf("server started on http://localhost:%s", port)
	if managed {
		return serveManaged(":"+port, server, updates, readyFile, build)
	}
	if err := server.Run(":" + port); err != nil {
		logger.FatalLog("failed to start HTTP server: " + err.Error())
		return 1
	}
	return 0
}
