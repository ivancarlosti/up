// This file holds an OPT-IN integration check of the membership gossip
// (cluster_peers.go learnPeers/forgetNode/rememberNode,
// plans/2026-12-04-federated-membership-gossip.md): the members a peer reports are
// INSERTED and never overwrite a node this one already has, the ping answer of this
// node carries them back, and a node removed here is not taught back by a peer.
//
// It is skipped unless UP_SCRATCH_DSN points at a MariaDB/MySQL database and it runs
// inside a transaction that is rolled back at the end. The usual way to run it:
//
//	docker run --rm -d --name up-registry-verify -p 127.0.0.1:3311:3306 \
//	  -e MARIADB_ROOT_PASSWORD=root -e MARIADB_DATABASE=up mariadb:11
//	UP_SCRATCH_DSN='root:root@tcp(127.0.0.1:3311)/up?charset=utf8mb4&parseTime=true&loc=UTC' \
//	  go test ./internal/services/ -run TestLearnPeersLive -v
//	docker rm -f up-registry-verify
//
// Why it needs a real engine: the whole security of the gossip is the SHAPE of the
// write (`INSERT ... ON DUPLICATE KEY UPDATE` on two tables), and only a real engine
// shows that an existing row survives it — a plain upsert would pass every unit test
// and still let a peer re-point the URL of a node this one already knows.
package services

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/models"
)

// TestLearnPeersLive pins the registry merge end to end.
func TestLearnPeersLive(t *testing.T) {
	tx := scratchTx(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := tx.AutoMigrate(&models.Node{}, &models.SyncPeer{}, &models.SyncForgottenNode{}); err != nil {
		t.Fatalf("creating the tables: %v", err)
	}

	// A per-run suffix keeps the scratch database reusable across runs.
	suffix := time.Now().UTC().Format("20060102150405.000000")
	selfID := "us01-" + suffix
	knownID := "br01-" + suffix
	newID := "br02-" + suffix

	cfg := &config.Config{
		ClusterEnabled: true,
		ClusterMode:    config.ClusterModeFederated,
		ClusterPeerAPI: true,
		NodeID:         selfID,
		NodeName:       "US",
		AppURL:         "http://up-us01:3000",
	}
	svc := NewClusterService(tx, cfg, log, nil, nil)

	seedNode(t, tx, models.Node{NodeID: selfID, Name: "US", APIURL: "http://up-us01:3000", Status: models.NodeStatusOnline})
	seedNode(t, tx, models.Node{NodeID: knownID, Name: "Brazil 1", APIURL: "http://up-br01:3000", Status: models.NodeStatusOnline})

	// What the primary answers with: the whole cluster, this node included, and one
	// member this node has never heard of. The URL of the KNOWN node is different on
	// purpose: a peer must never be able to re-point it.
	registry := []RegistryNode{
		{NodeID: selfID, NodeName: "US", APIURL: "http://up-us01:3000"},
		{NodeID: knownID, NodeName: "Brazil 1", APIURL: "http://evil-br01:9999"},
		{NodeID: newID, NodeName: "Brazil 2", APIURL: "http://up-br02:3000/"},
	}

	svc.learnPeers(ctx, registry)

	// The new member is inserted, offline and unknown: it is only trusted once it
	// answers a signed ping itself.
	learned := nodeRow(t, tx, newID)
	if learned.APIURL != "http://up-br02:3000" {
		t.Fatalf("api_url = %q, want the trailing slash trimmed", learned.APIURL)
	}
	if learned.Status != models.NodeStatusOffline {
		t.Fatalf("status = %q, want %q until the node answers a ping itself",
			learned.Status, models.NodeStatusOffline)
	}
	if learned.Name != "Brazil 2" {
		t.Fatalf("name = %q, want Brazil 2", learned.Name)
	}

	// The peer row exists, or the ping loop would still never contact the node.
	var peer models.SyncPeer
	if err := tx.Where("peer_node_id = ?", newID).First(&peer).Error; err != nil {
		t.Fatalf("the learned node has no sync_peers row: %v", err)
	}
	if peer.PeerAPIURL != "http://up-br02:3000" || peer.Status != models.PeerStatusUnknown {
		t.Fatalf("peer row = %+v, want the learned URL and status unknown", peer)
	}

	// Insert only: the node this one already knew keeps its own URL.
	if kept := nodeRow(t, tx, knownID); kept.APIURL != "http://up-br01:3000" {
		t.Fatalf("a peer re-pointed a known node: api_url = %q", kept.APIURL)
	}

	// Its own registry now publishes the learned member, which is what lets a THIRD
	// node that joined after it learn the same member.
	view := svc.RegistryView(ctx)
	if !containsNode(view, newID) || !containsNode(view, selfID) {
		t.Fatalf("RegistryView() = %+v, want it to carry %s and %s", view, newID, selfID)
	}

	// A second ping teaches nothing: the rows are already there (no duplicates, and
	// nodes.node_id is unique, so a second insert would fail the test loudly).
	svc.learnPeers(ctx, registry)
	var count int64
	if err := tx.Model(&models.Node{}).Where("node_id = ?", newID).Count(&count).Error; err != nil {
		t.Fatalf("counting: %v", err)
	}
	if count != 1 {
		t.Fatalf("%d rows for %s, want 1", count, newID)
	}

	// Removal is remembered: the same registry does not teach the node back, which is
	// what keeps "Remove node" from being undone on the next cycle.
	if err := svc.RemoveNode(ctx, newID); err != nil {
		t.Fatalf("RemoveNode: %v", err)
	}
	svc.learnPeers(ctx, registry)
	if exists(t, tx, newID) {
		t.Fatal("a removed node came back from a peer's registry")
	}

	// ...and joining again is the only way back in.
	if err := svc.rememberNode(ctx, newID); err != nil {
		t.Fatalf("rememberNode: %v", err)
	}
	svc.learnPeers(ctx, registry)
	if !exists(t, tx, newID) {
		t.Fatal("a node that joined again must be learnable again")
	}
}

// seedNode inserts a node with the timestamps the service would set.
func seedNode(t *testing.T, tx *gorm.DB, node models.Node) {
	t.Helper()
	now := time.Now().UTC()
	node.CreatedAt = now
	node.UpdatedAt = now
	if err := tx.Create(&node).Error; err != nil {
		t.Fatalf("creating node %s: %v", node.NodeID, err)
	}
}

// nodeRow re-reads a node inside the scratch transaction.
func nodeRow(t *testing.T, tx *gorm.DB, nodeID string) models.Node {
	t.Helper()
	var node models.Node
	if err := tx.Where("node_id = ?", nodeID).First(&node).Error; err != nil {
		t.Fatalf("reading node %s: %v", nodeID, err)
	}
	return node
}

// exists reports whether the registry still holds the node.
func exists(t *testing.T, tx *gorm.DB, nodeID string) bool {
	t.Helper()
	var count int64
	if err := tx.Model(&models.Node{}).Where("node_id = ?", nodeID).Count(&count).Error; err != nil {
		t.Fatalf("counting %s: %v", nodeID, err)
	}
	return count > 0
}

// containsNode reports whether a published registry carries the node.
func containsNode(view []RegistryNode, nodeID string) bool {
	for _, entry := range view {
		if entry.NodeID == nodeID {
			return true
		}
	}
	return false
}
