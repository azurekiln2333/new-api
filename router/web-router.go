package router

import (
	"bytes"
	"embed"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// WebAssets holds the embedded dashboard frontend assets.
type WebAssets struct {
	BuildFS   embed.FS
	IndexPage []byte
}

func SetWebRouter(router *gin.Engine, assets WebAssets, pluginDispatcher gin.HandlerFunc) {
	// Keep both variants immutable. Runtime changes need no rebuild and the
	// public HTML never embeds administrator-supplied homepage content.
	marker := []byte("__CUSTOM_HOME_PAGE__")
	defaultPage := bytes.Replace(assets.IndexPage, marker, []byte("false"), 1)
	customPage := bytes.Replace(assets.IndexPage, marker, []byte("true"), 1)
	frontendFS := common.EmbedFolder(assets.BuildFS, "web/dist")
	compress := gzip.Gzip(gzip.DefaultCompression)

	router.NoRoute(
		pluginDispatcher,
		middleware.RouteTag("web"),
		func(c *gin.Context) {
			// ServeFrontendFiles sends build files already compressed.
			if !frontendFS.Exists("/", c.Request.URL.Path) {
				compress(c)
			}
		},
		middleware.AccessTokenAudit(),
		middleware.GlobalWebRateLimit(frontendFS),
		middleware.Cache(),
		func(c *gin.Context) {
			// Decide before serving the SPA so a fresh installation never paints
			// the homepage while the browser waits for the setup status.
			if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/" && !constant.Setup {
				c.Header("Cache-Control", "no-store")
				c.Redirect(http.StatusFound, "/setup")
				c.Abort()
			}
		},
		middleware.ServeFrontendFiles(frontendFS),
		func(c *gin.Context) {
			if strings.HasPrefix(c.Request.RequestURI, "/v1") || strings.HasPrefix(c.Request.RequestURI, "/api") || strings.HasPrefix(c.Request.RequestURI, "/assets") {
				controller.RelayNotFound(c)
				return
			}
			c.Header("Cache-Control", "no-cache")
			common.OptionMapRWMutex.RLock()
			custom := common.OptionMap["HomePageContent"] != ""
			common.OptionMapRWMutex.RUnlock()
			page := defaultPage
			if custom {
				page = customPage
			}
			c.Data(http.StatusOK, "text/html; charset=utf-8", page)
		},
	)
}
