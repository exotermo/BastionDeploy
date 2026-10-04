package handler

import (
	"net/http"

	"exodeploy/internal/domain"
	"github.com/gin-gonic/gin"
)

// Legacy webhook execution has been removed. Only an approved ActionRequest
// can enter the worker's execution path.
func NewStatusHandler(repo domain.DeployRepository) gin.HandlerFunc {
	return func(c *gin.Context) {
		deploys, err := repo.FindByApp(c.Param("app"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "erro ao buscar deploys"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"app": c.Param("app"), "deploys": deploys})
	}
}
