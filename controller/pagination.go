package controller

import (
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/common/i18n"
)

const maxPageSize = 50

func parsePagination(c *gin.Context, strictPage bool) (offset, limit int, ok bool) {
	query := c.Request.URL.Query()
	limit = config.ItemsPerPage
	if sizes := query["page_size"]; len(sizes) > 0 {
		size, err := strconv.Atoi(sizes[0])
		if err != nil || size < 1 || size > maxPageSize {
			return 0, 0, false
		}
		limit = size
	}

	page := 0
	if pages := query["p"]; len(pages) > 0 {
		parsed, err := strconv.Atoi(pages[0])
		if err == nil && parsed >= 0 {
			page = parsed
		} else if strictPage || (parsed > 0 && errors.Is(err, strconv.ErrRange)) {
			return 0, 0, false
		}
	}
	if limit <= 0 || page > math.MaxInt/limit {
		return 0, 0, false
	}
	return page * limit, limit, true
}

func writeInvalidPagination(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": false, "message": i18n.Translate(c, "invalid_parameter")})
}
