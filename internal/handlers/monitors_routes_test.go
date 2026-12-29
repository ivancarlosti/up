package handlers

import (
	"log/slog"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/ivancarlosti/up/internal/config"
)

// TestMonitorReportRoutesRegistered pins the two routes of the new report and
// transition features: the single monitor page requests both, so a missing
// route would only show up as a broken page after deployment.
func TestMonitorReportRoutesRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	container := &Container{Cfg: &config.Config{}, Log: slog.Default()}

	defer func() {
		if recovered := recover(); recovered != nil {
			t.Fatalf("registering the admin routes panicked: %v", recovered)
		}
	}()
	container.registerAdmin(engine)

	wanted := map[string]bool{
		"GET /api/monitors/:id/transitions": false,
		"GET /api/monitors/:id/report":      false,
	}
	for _, route := range engine.Routes() {
		key := route.Method + " " + route.Path
		if _, ok := wanted[key]; ok {
			wanted[key] = true
		}
	}
	for route, found := range wanted {
		if !found {
			t.Errorf("route %s is not registered", route)
		}
	}
}
