package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/calabinet/calabi/apps/calabi-coord/internal/core"
	meshproto "github.com/calabinet/calabi/pkg/mesh-proto"
)

// selfHostedEnv states the whole environment wire() reads, for a self-hosted
// coordinator with no database, so a case can't inherit a DSN, an identity
// service or a DERP map from the shell.
func selfHostedEnv(t *testing.T, policyFile string) {
	t.Helper()
	for _, p := range []string{envPrefix, legacyEnvPrefix} {
		for _, k := range []string{
			"IDENTITY_ADDR", "DB_DSN", "AUTHKEYS_FILE", "DEV_AUTH_KEY",
			"DERP_MAP_FILE", "DERP_ADDR", "DERP_HOME_REGION", "DERP_STUN_PORT",
			"QUOTA_ADDR", "NODE_QUOTA", "METERING_ADDR", "CONN_RECORDS", "CONN_RECORD_RETENTION_DAYS",
			edgeAddrEnv, edgePinEnv, edgeTrustEnv, edgeProbeAddrEnv,
			relayGrantKeyEnv, grantPubkeyFileEnv, "POLICY_FILE",
		} {
			t.Setenv(p+"_"+k, "")
		}
	}
	t.Setenv("CALABI_DB_DSN", "")
	t.Setenv("QUOTA_SVC_ADDR", "")
	t.Setenv(envPrefix+"_"+relayGrantKeyEnv, filepath.Join(t.TempDir(), "coord-grant.key"))
	t.Setenv(envPrefix+"_POLICY_FILE", policyFile)
}

func registerTagged(t *testing.T, coord *core.Coordinator, name string, keyByte byte, tags ...string) *core.Node {
	t.Helper()
	var k meshproto.NodeKey
	for i := range k {
		k[i] = keyByte
	}
	n, err := coord.Register(context.Background(), core.RegisterInput{Meshnet: 1, Name: name, NodeKey: k, Tags: tags})
	if err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return n
}

// Self-hosted coordinators always run full-mesh (allow-all) with ACL and
// connection records disabled; those capabilities are reserved for the platform.
func TestSelfHostedEnforcesAllowAllAndDisablesACLAndConnRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acl.json")
	if err := os.WriteFile(path, []byte(`{"acls":[{"action":"accept","src":["tag:dev"],"dst":["tag:db"],"ports":["5432"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selfHostedEnv(t, path)
	coord, _, err := wire(quietLogger())
	if err != nil {
		t.Fatalf("wire: %v", err)
	}
	if coord.ACL != nil || coord.ACLRevisions != nil || coord.ConnRecords != nil {
		t.Fatalf("self-hosted coord should not wire ACL/ACLRevisions/ConnRecords: acl=%v revs=%v conn=%v",
			coord.ACL != nil, coord.ACLRevisions != nil, coord.ConnRecords != nil)
	}
	dev := registerTagged(t, coord, "dev", 1, "tag:dev")
	other := registerTagged(t, coord, "other", 2, "tag:other")

	nm, err := coord.NetMapFor(context.Background(), other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(nm.Peers) != 1 || nm.Peers[0].ID != dev.ID {
		t.Fatalf("other's peers = %+v, want allow-all including dev", nm.Peers)
	}
	want := []core.FilterRule{{
		SrcCIDRs: []string{"0.0.0.0/0", "::/0"},
		DstPorts: []core.PortRange{{First: 0, Last: 65535}},
	}}
	if !reflect.DeepEqual(nm.PacketFilter, want) {
		t.Fatalf("other's filter = %+v, want allow-all %+v", nm.PacketFilter, want)
	}
}

// Platform fallback policy file still compiles ports into the packet filter.
func TestPlatformPolicyFilePortsReachThePacketFilter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acl.json")
	if err := os.WriteFile(path, []byte(`{"acls":[{"action":"accept","src":["tag:dev"],"dst":["tag:db"],"ports":["5432"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	selfHostedEnv(t, path)
	coord := &core.Coordinator{
		Nodes:  core.NewMemNodeStore(),
		IPAM:   core.NewMemIPAM(),
		Policy: core.ACLFilter{Fallback: policyStore(quietLogger())},
		DERP:   core.StaticDERP{},
	}
	dev := registerTagged(t, coord, "dev", 1, "tag:dev")
	db := registerTagged(t, coord, "db", 2, "tag:db")

	nm, err := coord.NetMapFor(context.Background(), db.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(nm.Peers) != 1 || nm.Peers[0].Name != "dev" {
		t.Fatalf("db's peers = %+v, want dev", nm.Peers)
	}
	want := []core.FilterRule{{
		SrcCIDRs: []string{dev.Overlay.String() + "/32"},
		DstPorts: []core.PortRange{{First: 5432, Last: 5432}},
	}}
	if !reflect.DeepEqual(nm.PacketFilter, want) {
		t.Fatalf("db's filter = %+v, want %+v", nm.PacketFilter, want)
	}
}
