package controller

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"jiewai-api/common/config"
	"jiewai-api/model"
)

func TestParsePagination(t *testing.T) {
	oldItemsPerPage := config.ItemsPerPage
	config.ItemsPerPage = 2
	t.Cleanup(func() { config.ItemsPerPage = oldItemsPerPage })

	maxPage := strconv.Itoa(math.MaxInt)
	maxPageAtSize50 := strconv.Itoa(math.MaxInt / 50)
	tests := []struct {
		name       string
		query      string
		strictPage bool
		wantOffset int
		wantLimit  int
		wantOK     bool
	}{
		{name: "default page and size", wantLimit: 2, wantOK: true},
		{name: "configured default size", query: "p=3", wantOffset: 6, wantLimit: 2, wantOK: true},
		{name: "minimum size", query: "page_size=1&p=2", wantOffset: 2, wantLimit: 1, wantOK: true},
		{name: "maximum size", query: "page_size=50&p=2", wantOffset: 100, wantLimit: 50, wantOK: true},
		{name: "empty size", query: "page_size="},
		{name: "noninteger size", query: "page_size=2.5"},
		{name: "zero size", query: "page_size=0"},
		{name: "negative size", query: "page_size=-2"},
		{name: "size above maximum", query: "page_size=51"},
		{name: "size outside int range", query: "page_size=" + maxPage + "0"},
		{name: "lenient malformed page", query: "p=bad&page_size=20", wantLimit: 20, wantOK: true},
		{name: "lenient negative page", query: "p=-1&page_size=20", wantLimit: 20, wantOK: true},
		{name: "strict omitted page", query: "page_size=20", strictPage: true, wantLimit: 20, wantOK: true},
		{name: "strict empty page", query: "p=", strictPage: true},
		{name: "strict malformed page", query: "p=bad", strictPage: true},
		{name: "strict negative page", query: "p=-1", strictPage: true},
		{name: "maximum offset", query: "p=" + maxPage + "&page_size=1", wantOffset: math.MaxInt, wantLimit: 1, wantOK: true},
		{name: "maximum page at size 50", query: "p=" + maxPageAtSize50 + "&page_size=50", wantOffset: (math.MaxInt / 50) * 50, wantLimit: 50, wantOK: true},
		{name: "offset overflow with default size", query: "p=" + maxPage},
		{name: "offset overflow with requested size", query: "p=" + strconv.Itoa(math.MaxInt/50+1) + "&page_size=50", strictPage: true},
		{name: "positive page outside int range", query: "p=" + maxPage + "0&page_size=1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/?"+tt.query, nil)
			offset, limit, ok := parsePagination(c, tt.strictPage)
			if offset != tt.wantOffset || limit != tt.wantLimit || ok != tt.wantOK {
				t.Errorf("parsePagination = (%d, %d, %t), want (%d, %d, %t)", offset, limit, ok, tt.wantOffset, tt.wantLimit, tt.wantOK)
			}
		})
	}
}

func TestListHandlersUseRequestedPagination(t *testing.T) {
	db := newAuditTestDB(t, &model.User{}, &model.Channel{}, &model.Token{}, &model.Redemption{}, &model.Log{}, &model.AuditLog{})
	oldDB, oldLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })

	caller := model.User{Id: 1, Username: "pagination-1", Role: model.RoleAdminUser}
	for id := 1; id <= 3; id++ {
		label := "pagination-" + strconv.Itoa(id)
		rows := []any{
			&model.User{Id: id, Username: label, Role: model.RoleAdminUser, AffCode: label},
			&model.Channel{Id: id},
			&model.Token{Id: id, UserId: caller.Id, Key: label},
			&model.Redemption{Id: id, Key: label},
			&model.Log{Id: id, UserId: caller.Id, Type: model.LogTypeConsume, Content: label},
			&model.AuditLog{ID: int64(id), OwnerID: caller.Id, ActorID: caller.Id, Category: model.AuditCategorySecurity},
		}
		for _, row := range rows {
			if err := db.Create(row).Error; err != nil {
				t.Fatalf("seed %T: %v", row, err)
			}
		}
	}

	type listEntry struct {
		ID      int    `json:"id"`
		Content string `json:"content"`
	}
	type listResponse struct {
		Success bool        `json:"success"`
		Message string      `json:"message"`
		Data    []listEntry `json:"data"`
	}
	tests := []struct {
		path    string
		handler gin.HandlerFunc
		want    listEntry
	}{
		{"/api/admin/channel/", GetAllChannels, listEntry{ID: 2}},
		{"/api/admin/user/", GetAllUsers, listEntry{ID: 2}},
		{"/api/token/", GetAllTokens, listEntry{ID: 2}},
		{"/api/admin/redemption/", GetAllRedemptions, listEntry{ID: 2}},
		{"/api/admin/log/?category=call", GetAllLogs, listEntry{ID: 2, Content: "pagination-2"}},
		{"/api/log/self?category=call", GetUserLogs, listEntry{Content: "pagination-2"}},
		{"/api/admin/audit/", GetAuditLogs, listEntry{ID: 2}},
		{"/api/audit/self", GetSecurityLogs, listEntry{ID: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			separator := "?"
			if strings.Contains(tt.path, "?") {
				separator = "&"
			}
			request := httptest.NewRequest(http.MethodGet, tt.path+separator+"p=1&page_size=1", nil)
			response := callMoneyTestHandler[listResponse](t, tt.handler, request, caller)
			if !response.Success || len(response.Data) != 1 || response.Data[0] != tt.want {
				t.Fatalf("response = %+v, want success with one row %+v", response, tt.want)
			}

			request = httptest.NewRequest(http.MethodGet, tt.path+separator+"page_size=51", nil)
			response = callMoneyTestHandler[listResponse](t, tt.handler, request, caller)
			if response.Success || response.Message == "" {
				t.Errorf("response = %+v, want an error for page_size=51", response)
			}
		})
	}
}
