package handler

import (
	"exodeploy/internal/actionrequest"
	"exodeploy/internal/domain"
	"exodeploy/internal/repository"
	"exodeploy/pkg/middleware"

	"github.com/gin-gonic/gin"
)

func RegisterRoutes(r *gin.Engine, webhookSecret string, deployRepo domain.DeployRepository, intents repository.IntentRepository, prelo actionrequest.Client, policy IntakePolicy) {
	r.GET("/", func(c *gin.Context) {
		c.JSON(200, gin.H{"service": "BastionDeploy API", "version": "1.0.0"})
	})

	v1 := r.Group("/api/v1")
	{
		// Público: load balancers e health checks
		v1.GET("/health", HealthCheck)

		// Protegidos por API Key
		authed := v1.Group("", middleware.RequireAPIKey())
		{
			authed.GET("/stats", NewStatsHandler(deployRepo))
			authed.GET("/apps/status", NewAppsStatusHandler(deployRepo))
			authed.GET("/deploys", NewDeploysHandler(deployRepo))

			deploy := authed.Group("/deploy")
			{
				deploy.GET("/status/:app", NewStatusHandler(deployRepo))
			}

			// Old push webhook is disabled: a push is an intent, never permission.
			v1.POST("/deploy/webhook", func(c *gin.Context) { c.JSON(410, gin.H{"error": "use signed /deploy/intents"}) })
			v1.POST("/deploy/intents", middleware.ValidateGitHubWebhook(webhookSecret),
				(Intake{Store: intents, Prelo: prelo, Policy: policy}).Handle)
		}
	}
}
