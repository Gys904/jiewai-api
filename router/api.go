package router

import (
	"jiewai-api/controller"
	"jiewai-api/controller/auth"
	"jiewai-api/middleware"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.GlobalAPIRateLimit(), middleware.Audit())
	{
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.GET("/model-catalog", controller.GetModelCatalog)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/about", controller.GetAbout)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/verification", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.CriticalRateLimit(), controller.ResetPassword)
		oauth := auth.NewOAuthHandlers()
		for _, provider := range []string{"github", "google"} {
			path := "/oauth/" + provider
			apiRouter.POST(path+"/start", middleware.CriticalRateLimit(), oauth.Start(provider))
			apiRouter.POST(path, middleware.CriticalRateLimit(), oauth.Complete(provider))
		}
		apiRouter.GET("/oauth/email/bind", middleware.CriticalRateLimit(), middleware.UserAuth(), controller.EmailBind)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/register", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.Register)
			userRoute.POST("/login", middleware.CriticalRateLimit(), middleware.TurnstileCheck(), controller.Login)
			userRoute.GET("/logout", controller.Logout)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.UserAuth())
			{
				selfRoute.GET("/dashboard", controller.GetUserDashboard)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.PUT("/self", controller.UpdateSelf)
				selfRoute.DELETE("/self", controller.DeleteSelf)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.POST("/topup", controller.TopUp)

				systemTokens := selfRoute.Group("/system_tokens", middleware.RequireUserSession)
				systemTokens.GET("", controller.ListSystemTokens)
				systemTokens.POST("", controller.AddSystemToken)
				systemTokens.DELETE("/:id", controller.DeleteSystemToken)
			}
		}
		tokenRoute := apiRouter.Group("/token", middleware.UserAuth())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", controller.SearchTokens)
			tokenRoute.GET("/model-options", controller.GetTokenModelOptions)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
		}
		apiRouter.GET("/log/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		apiRouter.GET("/log/self", middleware.UserAuth(), controller.GetUserLogs)
		apiRouter.GET("/audit/self", middleware.UserAuth(), controller.GetSecurityLogs)

		adminRouter := apiRouter.Group("/admin")
		adminRouter.POST("/topup", middleware.AdminAuth(), controller.AdminTopUp)
		adminUserRoute := adminRouter.Group("/user", middleware.AdminAuth())
		{
			adminUserRoute.GET("/", controller.GetAllUsers)
			adminUserRoute.GET("/search", controller.SearchUsers)
			adminUserRoute.GET("/:id", controller.GetUser)
			adminUserRoute.POST("/", controller.CreateUser)
			adminUserRoute.POST("/manage", controller.ManageUser)
			adminUserRoute.PUT("/", controller.UpdateUser)
			adminUserRoute.DELETE("/:id", controller.DeleteUser)
		}
		optionRoute := adminRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.GET("/model_prices", controller.GetModelPrices)
			optionRoute.PUT("/model_prices", controller.UpdateModelPrice)
		}
		channelRoute := adminRouter.Group("/channel")
		channelRoute.Use(middleware.AdminAuth())
		{
			channelRoute.GET("/", controller.GetAllChannels)
			channelRoute.GET("/search", controller.SearchChannels)
			channelRoute.GET("/models", controller.ListAllModels)
			channelRoute.POST("/fetch_models", controller.FetchChannelModels)
			channelRoute.GET("/:id", controller.GetChannel)
			channelRoute.GET("/test", controller.TestChannels)
			channelRoute.GET("/test/:id", controller.TestChannel)
			channelRoute.GET("/update_balance/:id", controller.UpdateChannelBalance)
			channelRoute.POST("/", controller.AddChannel)
			channelRoute.PUT("/", controller.UpdateChannel)
			channelRoute.DELETE("/disabled", controller.DeleteDisabledChannel)
			channelRoute.DELETE("/:id", controller.DeleteChannel)
		}
		modelRoute := adminRouter.Group("/model", middleware.AdminAuth())
		{
			modelRoute.GET("/", controller.GetModelManagement)
			modelRoute.GET("/channels/:id/upstream", controller.FetchManagedUpstreamModels)
			modelRoute.POST("/channels/:id/test", controller.TestManagedModel)
			modelRoute.POST("/channels/:id/models", controller.ImportManagedModels)
			modelRoute.PUT("/channels/:id/models", controller.UpdateManagedModel)
			modelRoute.DELETE("/channels/:id/models", controller.DeleteManagedModel)
			modelRoute.POST("/groups", controller.CreateModelGroup)
			modelRoute.PUT("/groups/:id", controller.UpdateModelGroup)
			modelRoute.DELETE("/groups/:id", controller.DeleteModelGroup)
		}
		redemptionRoute := adminRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		logRoute := adminRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		logRoute.DELETE("/", middleware.RootAuth(), controller.DeleteHistoryLogs)
		logRoute.GET("/retention", middleware.RootAuth(), controller.GetLogRetention)
		logRoute.PUT("/retention", middleware.RootAuth(), controller.SetLogRetention)
		logRoute.GET("/runtime", middleware.RootAuth(), controller.GetRuntimeLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		adminRouter.GET("/audit/", middleware.AdminAuth(), controller.GetAuditLogs)
		adminRouter.GET("/group/", middleware.AdminAuth(), controller.GetGroups)
		adminRouter.GET("/system/releases", middleware.AdminAuth(), controller.GetSystemReleases)
		updateRoute := adminRouter.Group("/system/update", middleware.RootAuth(), middleware.RequireUserSession)
		updateRoute.GET("", controller.GetOnlineUpdate)
		updateRoute.POST("", controller.StartOnlineUpdate)
	}
}
