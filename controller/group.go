package controller

import (
	"net/http"

	billingratio "jiewai-api/relay/billing/ratio"

	"github.com/gin-gonic/gin"
)

func GetGroups(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    billingratio.GroupNames(),
	})
}
