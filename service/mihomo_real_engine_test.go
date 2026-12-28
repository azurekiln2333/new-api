//go:build mihomo_real_engine

package service

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Real-kernel verification, owned by p4V. CI downloads the upstream mihomo
// release that matches the tag in the Dockerfile, verifies its SHA-256, exports
// the binary path and runs these tests together with the untagged probe test in
// mihomo_process_test.go. Helpers live in mihomo_real_engine_helpers_test.go.
func realMihomoBinary(t *testing.T) string {
	t.Helper()
	path := os.Getenv("MIHOMO_REAL_BINARY")
	if path == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("MIHOMO_REAL_BINARY must be set in CI so the real mihomo test cannot be skipped into a false pass")
		}
		t.Skip("MIHOMO_REAL_BINARY is not set")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the real kernel runs on Linux in CI")
	}
	return path
}

// legacyMihomoBootDocument is the exact document the old string literal
// produced. mihomo reads `rules: [MATCH,REJECT]` as two separate matchers, so
// the second entry has no target and the configuration check refuses it.
func legacyMihomoBootDocument(controller, secret string) string {
	return strings.Join([]string{
		"log-level: error",
		"mode: rule",
		"allow-lan: false",
		"find-process-mode: off",
		"external-controller: " + controller,
		"secret: " + secret,
		"profile: {store-selected: false, store-fake-ip: false}",
		"rules: [MATCH,REJECT]",
		"",
	}, "\n")
}

// TestRealMihomoRejectsTheLegacyInlineRuleList proves the old document fails
// `mihomo -t` while the document the product code generates passes it.
func TestRealMihomoRejectsTheLegacyInlineRuleList(t *testing.T) {
	binary := realMihomoBinary(t)
	secret := strings.Repeat("s", managedMihomoSecretLength)

	legacyDir := t.TempDir()
	legacyController := unusedLocalControllerAddress(t)
	legacyConfig := filepath.Join(legacyDir, "config.yaml")
	require.NoError(t, os.WriteFile(legacyConfig, []byte(legacyMihomoBootDocument(legacyController, secret)), 0o600))
	output, err := runMihomoCheck(context.Background(), binary, legacyDir, legacyConfig)
	require.Error(t, err, "mihomo -t must reject the legacy inline rule list")
	assert.NotContains(t, output, "test is successful", "mihomo -t must not accept the legacy document: %s", output)

	// The same check accepts the document the product generates. The real
	// kernel starts the generated boot config and answers on its own controller;
	// that config.yaml is then checked by `mihomo -t`.
	generatedWorkDir := restrictedWorkDir(t)
	process := &ManagedMihomoProcess{BinaryPath: binary, WorkDir: generatedWorkDir, Controller: unusedLocalControllerAddress(t), Startup: 20 * time.Second}
	t.Cleanup(process.Stop)
	_, _, err = process.Ensure(context.Background())
	require.NoError(t, err, "the generated boot config must start the real kernel")
	generatedConfig := filepath.Join(generatedWorkDir, "config.yaml")
	output, err = runMihomoCheck(context.Background(), binary, generatedWorkDir, generatedConfig)
	require.NoError(t, err, "mihomo -t must accept the generated boot config: %s", output)
	assert.Contains(t, output, "test is successful")
}

// TestRealMihomoRunsTheGeneratedBootConfig starts the product's generated
// document for real, checks the controller answers only with its own secret,
// installs one socks5 listener and node over the authenticated controller with
// the payload shape the product's sync uses, and sends one HTTP request through
// the listener. The request ends at a local socks5 origin; nothing leaves
// loopback.
func TestRealMihomoRunsTheGeneratedBootConfig(t *testing.T) {
	binary := realMihomoBinary(t)
	controller := unusedLocalControllerAddress(t)
	workDir := restrictedWorkDir(t)
	process := &ManagedMihomoProcess{BinaryPath: binary, WorkDir: workDir, Controller: controller, Startup: 20 * time.Second}
	t.Cleanup(process.Stop)

	lifecycle, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	secret, restarted, err := process.Ensure(lifecycle)
	require.NoError(t, err, "the generated boot config must start the real kernel")
	require.True(t, restarted)
	require.True(t, process.Running())

	assert.Error(t, process.waitControllerReady(context.Background(), strings.Repeat("x", managedMihomoSecretLength)),
		"a wrong secret must not reach the controller")

	originAddress := localSocks5Origin(t)
	originHost, originPortText, err := net.SplitHostPort(originAddress)
	require.NoError(t, err)
	originPort, err := net.LookupPort("tcp", originPortText)
	require.NoError(t, err)

	listenerPort := freeLoopbackPort(t)
	payload, err := yaml.Marshal(struct {
		AllowLAN        bool             `yaml:"allow-lan"`
		LogLevel        string           `yaml:"log-level"`
		Mode            string           `yaml:"mode"`
		FindProcessMode string           `yaml:"find-process-mode"`
		Proxies         []map[string]any `yaml:"proxies"`
		Listeners       []mihomoListener `yaml:"listeners"`
		Rules           []string         `yaml:"rules"`
	}{
		AllowLAN: true, LogLevel: "error", Mode: "rule", FindProcessMode: "off",
		Proxies: []map[string]any{{
			"name": "probe-leaf", "type": "socks5", "server": originHost, "port": originPort,
			"username": "leaf-user", "password": "leaf-password",
		}},
		Listeners: []mihomoListener{{
			Name: "probe-listener", Type: "socks", Listen: "127.0.0.1", Port: listenerPort, Proxy: "probe-leaf",
			Users: []mihomoListenerUser{{Username: "probe-user", Password: "probe-password"}},
		}},
		Rules: []string{"MATCH,REJECT"},
	})
	require.NoError(t, err)
	require.NoError(t, putMihomoConfig(context.Background(), controller, secret, payload))

	// The listener the product installs accepts an authenticated socks5 client
	// and the probe reaches the origin through it. The product's own
	// CheckMihomoListener also accepts the generated credential.
	t.Setenv("CRYPTO_SECRET", "synthetic-mihomo-real-engine-key")
	sealed, err := common.SealSecret([]byte("probe-password"), "proxies/password/1")
	require.NoError(t, err)
	nodeID := 1
	listener := &model.Proxy{Id: 1, NodeId: &nodeID, Protocol: "socks5", Host: "127.0.0.1", Port: listenerPort, Username: "probe-user", Password: sealed}
	require.NoError(t, CheckMihomoListener(context.Background(), listener))

	assert.Equal(t, "mihomo-real-probe", socks5HTTPGet(t, "127.0.0.1", listenerPort, "probe-user", "probe-password", originHost, originPort))
}

// TestRealMihomoSendsALandingNodeThroughItsFront imports a two-hop subscription,
// lets the product build its local plan and runs it on the real kernel. The
// front relays to the landing node; a request that skipped the front would never
// be counted there.
func TestRealMihomoSendsALandingNodeThroughItsFront(t *testing.T) {
	binary := realMihomoBinary(t)
	managedProxyStoreFixture(t)
	front, relayed := localSocks5Relay(t)
	landing := localSocks5Origin(t)
	node := func(name, address, extra string) string {
		host, port, err := net.SplitHostPort(address)
		require.NoError(t, err)
		return "  - {name: " + name + ", type: socks5, server: " + host + ", port: " + port + ", username: leaf-user, password: leaf-password" + extra + "}\n"
	}
	nodes := importChainFixture(t, "Real chain", "proxies:\n"+node("Front", front, "")+node("Landing", landing, ", dialer-proxy: Relay")+
		"proxy-groups:\n  - {name: Relay, type: fallback, proxies: [Landing, Front]}\n  - {name: Balance, type: load-balance, proxies: [Landing]}\n")
	localMihomoFixture(t, model.DB)
	enableChainNode(t, nodes["Landing"])
	enableChainNode(t, nodes["Balance"])
	snapshot, listenerSecret, err := model.BeginLocalMihomoPlan(t.Context(), "synthetic-controller-secret")
	require.NoError(t, err)
	payload, proxies, skipped, err := buildLocalMihomoPlan(t.Context(), snapshot, string(listenerSecret))
	require.NoError(t, err)
	require.Empty(t, skipped)
	require.Len(t, proxies, 2)

	workDir := restrictedWorkDir(t)
	planPath := filepath.Join(t.TempDir(), "plan.yaml")
	require.NoError(t, os.WriteFile(planPath, payload, 0o600))
	output, err := runMihomoCheck(context.Background(), binary, filepath.Dir(planPath), planPath)
	require.NoError(t, err, "mihomo -t must accept the generated plan: %s", output)

	controller := unusedLocalControllerAddress(t)
	process := &ManagedMihomoProcess{BinaryPath: binary, WorkDir: workDir, Controller: controller, Startup: 20 * time.Second}
	t.Cleanup(process.Stop)
	secret, _, err := process.Ensure(t.Context())
	require.NoError(t, err)
	require.NoError(t, putMihomoConfig(context.Background(), controller, secret, payload))
	for _, proxy := range proxies {
		username, password, err := model.LocalListenerCredentials(*proxy.NodeId, string(listenerSecret))
		require.NoError(t, err)
		before := relayed(landing)
		assert.Equal(t, "mihomo-real-probe", socks5HTTPGet(t, "127.0.0.1", proxy.Port, username, password, "127.0.0.1", 9))
		assert.Greater(t, relayed(landing), before, "the landing server is only reached through the front")
	}
}
