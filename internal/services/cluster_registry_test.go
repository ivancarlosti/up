package services

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestRegistryToLearn pins what a peer is allowed to teach.
//
// The membership of a federated cluster is learned at join time, so a node added
// later is invisible to every node that joined before it (docs/clustering-modes.md
// §9). The ping response now carries the peer's registry, and this is the filter
// that decides what of it is inserted — the whole security of the gossip is here:
// never itself, never a node already known (a peer must not be able to re-point a
// member), never a URL the join flow would refuse, and never unbounded.
func TestRegistryToLearn(t *testing.T) {
	known := map[string]bool{"br02": true, "gone": true}

	cases := []struct {
		name     string
		self     string
		entries  []RegistryNode
		want     []string
		wantURLs map[string]string
	}{
		{
			name:    "an unknown node is learned",
			self:    "us01",
			entries: []RegistryNode{{NodeID: "es01", NodeName: "Spain", APIURL: "http://up-es01:3000"}},
			want:    []string{"es01"},
		},
		{
			name:    "the node itself is never learned from a peer",
			self:    "us01",
			entries: []RegistryNode{{NodeID: "us01", NodeName: "US", APIURL: "http://up-us01:3000"}},
		},
		{
			name:    "a node already registered is left alone",
			self:    "us01",
			entries: []RegistryNode{{NodeID: "br02", NodeName: "Brazil", APIURL: "http://evil:3000"}},
		},
		{
			name:    "a node this node removed is not taught back",
			self:    "us01",
			entries: []RegistryNode{{NodeID: "gone", NodeName: "Removed", APIURL: "http://up-gone:3000"}},
		},
		{
			name:    "an entry without an identity is ignored",
			self:    "us01",
			entries: []RegistryNode{{NodeID: "   ", NodeName: "Ghost", APIURL: "http://up-ghost:3000"}},
		},
		{
			name: "a URL the join flow would refuse is dropped",
			self: "us01",
			entries: []RegistryNode{
				{NodeID: "a", NodeName: "Gopher", APIURL: "gopher://up-a:70/_x"},
				{NodeID: "b", NodeName: "Creds", APIURL: "http://user:pass@up-b:3000"},
				{NodeID: "c", NodeName: "NoScheme", APIURL: "up-c:3000"},
			},
		},
		{
			name: "a URL longer than the column is refused, not truncated",
			self: "us01",
			entries: []RegistryNode{
				{NodeID: "d", NodeName: "Long", APIURL: "http://up-d:3000/" + strings.Repeat("x", 260)},
			},
		},
		{
			name: "a duplicate inside one registry is inserted once",
			self: "us01",
			entries: []RegistryNode{
				{NodeID: "es01", NodeName: "Spain", APIURL: "http://up-es01:3000"},
				{NodeID: "es01", NodeName: "Spain again", APIURL: "http://up-es01:3001"},
			},
			want:     []string{"es01"},
			wantURLs: map[string]string{"es01": "http://up-es01:3000"},
		},
		{
			name: "the URL loses its trailing slash and an empty name falls back to the id",
			self: "us01",
			entries: []RegistryNode{
				{NodeID: "es01", NodeName: "  ", APIURL: "http://up-es01:3000/"},
			},
			want:     []string{"es01"},
			wantURLs: map[string]string{"es01": "http://up-es01:3000"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := registryToLearn(tc.self, tc.entries, known)
			if len(got) != len(tc.want) {
				t.Fatalf("registryToLearn() = %+v, want %d entries (%v)", got, len(tc.want), tc.want)
			}
			for i, nodeID := range tc.want {
				if got[i].NodeID != nodeID {
					t.Fatalf("entry %d = %q, want %q", i, got[i].NodeID, nodeID)
				}
				if got[i].NodeName == "" {
					t.Fatalf("entry %q lost its name: the column is NOT NULL", nodeID)
				}
				if want, ok := tc.wantURLs[nodeID]; ok && got[i].APIURL != want {
					t.Fatalf("api_url = %q, want %q", got[i].APIURL, want)
				}
			}
		})
	}
}

// TestRegistryToLearnIsBounded covers the cap: a wrong or hostile registry cannot
// turn one ping into unbounded work.
func TestRegistryToLearnIsBounded(t *testing.T) {
	entries := make([]RegistryNode, 0, peerMaxRegistryNodes+10)
	for i := 0; i < peerMaxRegistryNodes+10; i++ {
		entries = append(entries, RegistryNode{
			NodeID:   fmt.Sprintf("node-%03d", i),
			NodeName: "node",
			APIURL:   fmt.Sprintf("http://up-%03d:3000", i),
		})
	}
	got := registryToLearn("us01", entries, nil)
	if len(got) != peerMaxRegistryNodes {
		t.Fatalf("registryToLearn() returned %d entries, want the %d cap",
			len(got), peerMaxRegistryNodes)
	}
}

// TestRegistryToLearnClipsTheName covers the column size: nodes.name is 150
// characters, and a peer must not be able to make the insert fail (or be truncated
// by the database in the middle of a multi-byte rune).
func TestRegistryToLearnClipsTheName(t *testing.T) {
	long := strings.Repeat("é", 200)
	got := registryToLearn("us01", []RegistryNode{
		{NodeID: "es01", NodeName: long, APIURL: "http://up-es01:3000"},
	}, nil)
	if len(got) != 1 {
		t.Fatalf("registryToLearn() = %+v, want one entry", got)
	}
	if runes := []rune(got[0].NodeName); len(runes) != 150 {
		t.Fatalf("name clipped to %d runes, want 150", len(runes))
	}
}

// TestPingResponseRegistryIsAdditive pins the compatibility rule: the field is
// omitted when a node has nothing to publish (an older build learns nothing and an
// older receiver ignores it), and a payload without it still decodes.
func TestPingResponseRegistryIsAdditive(t *testing.T) {
	raw, err := json.Marshal(PingResponse{NodeID: "us01", ProtocolVersion: 3})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"nodes"`) {
		t.Fatalf("an empty registry must be omitted, got %s", raw)
	}

	raw, err = json.Marshal(PingResponse{NodeID: "us01", Nodes: []RegistryNode{
		{NodeID: "br01", NodeName: "Brazil", APIURL: "http://up-br01:3000"},
	}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back PingResponse
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.Nodes) != 1 || back.Nodes[0].NodeID != "br01" {
		t.Fatalf("the registry did not survive the round trip: %s", raw)
	}

	// A peer that does not send the field (an older build) must decode to nothing,
	// not to an error: the ping is the first thing an old node answers.
	var legacy PingResponse
	if err := json.Unmarshal([]byte(`{"node_id":"br01","protocol_version":3}`), &legacy); err != nil {
		t.Fatalf("a payload without a registry must decode: %v", err)
	}
	if legacy.Nodes != nil {
		t.Fatalf("Nodes = %+v, want nil", legacy.Nodes)
	}
}
