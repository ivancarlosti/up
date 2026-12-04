package services

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/database"
	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/models"
)

// TestSetPrimaryRefusals covers the two states where POST /api/cluster/primary must
// answer with an error instead of a status, both of them before any database work:
//
//   - clustering is off, so there is no role to move (403, the same code the rest of
//     the cluster endpoints use);
//   - the cluster is federated, where the leader is derived and IsPrimary ignores
//     nodes.is_primary: writing the flag would look like it worked and change nothing.
func TestSetPrimaryRefusals(t *testing.T) {
	cases := []struct {
		name       string
		cfg        *config.Config
		wantStatus int
		wantCode   string
	}{
		{
			name:       "clustering disabled",
			cfg:        &config.Config{ClusterEnabled: false},
			wantStatus: 403,
			wantCode:   i18n.CodeClusterDisabled,
		},
		{
			name:       "federated cluster derives its leader",
			cfg:        &config.Config{ClusterEnabled: true, ClusterMode: config.ClusterModeFederated},
			wantStatus: 409,
			wantCode:   i18n.CodeClusterPrimaryDerived,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service := &ClusterService{cfg: tc.cfg}
			status, err := service.SetPrimary(context.Background(), "up-node-1")
			if status != nil {
				t.Fatalf("SetPrimary returned %+v, want nil", *status)
			}
			apiErr, ok := err.(*APIError)
			if !ok {
				t.Fatalf("SetPrimary error = %v, want an *APIError", err)
			}
			if apiErr.Status != tc.wantStatus || apiErr.Code != tc.wantCode {
				t.Errorf("SetPrimary = %d %s, want %d %s",
					apiErr.Status, apiErr.Code, tc.wantStatus, tc.wantCode)
			}
		})
	}
}

// TestClusterSetPrimaryLive pins the transaction behind the override against a real
// engine: the ghost row of the reported bug loses the role, the requested node gets
// it, and an unknown node is refused without touching the table.
//
// Opt-in: it is skipped unless UP_SCRATCH_DSN points at a throwaway MariaDB/MySQL
// database that is already migrated. Every row it writes is rolled back.
//
//	UP_SCRATCH_DSN='up:verify@tcp(127.0.0.1:3307)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestClusterSetPrimaryLive -v
func TestClusterSetPrimaryLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// The exact state an installation lands in after changing NODE_ID: the row of
	// the old identity still holds the role and was swept to offline, the new row
	// came up as secondary.
	rows := []models.Node{
		{NodeID: "up-node-1", Name: "Primary Node", Status: models.NodeStatusOffline, IsPrimary: true},
		{NodeID: "br01", Name: "br01", Status: models.NodeStatusOnline},
	}
	if err := tx.WithContext(ctx).Create(&rows).Error; err != nil {
		t.Fatalf("seeding the registry: %v", err)
	}

	promoted, err := database.SetPrimary(ctx, tx, " br01 ", log)
	if err != nil {
		t.Fatalf("SetPrimary(br01): %v", err)
	}
	if promoted.NodeID != "br01" || !promoted.IsPrimary {
		t.Fatalf("promoted %+v, want br01 as primary", *promoted)
	}

	assertSinglePrimary(t, tx, "br01")

	// A second call is a no-op: the operator double clicked, nothing moves.
	if _, err := database.SetPrimary(ctx, tx, "br01", log); err != nil {
		t.Fatalf("SetPrimary(br01) twice: %v", err)
	}
	assertSinglePrimary(t, tx, "br01")

	// A node that is not in the registry refuses the whole call.
	if _, err := database.SetPrimary(ctx, tx, "ghost", log); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("SetPrimary(ghost) error = %v, want gorm.ErrRecordNotFound", err)
	}
	if _, err := database.SetPrimary(ctx, tx, "   ", log); err == nil {
		t.Fatal("SetPrimary(\"   \") accepted an empty node id")
	}
	assertSinglePrimary(t, tx, "br01")

	// Moving the role back works too (the operator changed their mind).
	if _, err := database.SetPrimary(ctx, tx, "up-node-1", log); err != nil {
		t.Fatalf("SetPrimary(up-node-1): %v", err)
	}
	assertSinglePrimary(t, tx, "up-node-1")
}

// assertSinglePrimary checks the invariant the whole override exists to restore:
// one row claims the role and it is the expected one.
func assertSinglePrimary(t *testing.T, db *gorm.DB, want string) {
	t.Helper()
	var primaries []models.Node
	if err := db.Where("is_primary = ?", true).Find(&primaries).Error; err != nil {
		t.Fatalf("reading the primaries: %v", err)
	}
	if len(primaries) != 1 {
		t.Fatalf("%d primary rows, want 1", len(primaries))
	}
	if primaries[0].NodeID != want {
		t.Fatalf("primary is %q, want %q", primaries[0].NodeID, want)
	}
}
