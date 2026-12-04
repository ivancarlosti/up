package services

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/database"
	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/models"
)

// SetPrimary moves the primary role to nodeID (empty means this node) and returns
// the refreshed status.
//
// The role is a fact of the shared `nodes` table, so only shared mode can move it:
// a federated cluster derives the leader from each node's own member view (see
// docs/clustering-modes.md) and IsPrimary ignores the column there, which is why the
// call is refused instead of silently doing nothing.
//
// Why an operator needs this at all: ClaimSelf gives the role to the first node that
// boots and never moves it. An installation that ran without clustering (one row,
// primary) and later changes NODE_ID inserts a second row as secondary, leaving the
// role on a row that no longer reports heartbeats. The visible symptom is a page that
// says Secondary while `run_on=primary` monitors stop probing and, with
// notification_sender=PRIMARY_ONLY, no alert is sent at all.
func (s *ClusterService) SetPrimary(ctx context.Context, nodeID string) (*models.ClusterStatus, error) {
	if !s.cfg.ClusterEnabled {
		return nil, ErrForbidden(i18n.CodeClusterDisabled, "clustering is disabled on this node")
	}
	if s.Federated() {
		return nil, ErrConflict(i18n.CodeClusterPrimaryDerived,
			"a federated cluster derives its leader; nodes.is_primary is not used")
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = s.cfg.NodeID
	}

	node, err := database.SetPrimary(ctx, s.db, nodeID, s.log)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound(i18n.CodeNotFound, "node "+nodeID+" is not part of the cluster")
		}
		return nil, ErrInternal(err)
	}

	s.log.Info("cluster primary set", "node_id", node.NodeID, "by", s.cfg.NodeID)
	s.publish("cluster.nodes", nil)
	return s.Status(ctx)
}
