package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/sanjeevliv/mycni/pkg/ipam"
	"github.com/sanjeevliv/mycni/pkg/routing"
)

func TestInstallCNIBinary(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "agent-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	srcBin := filepath.Join(tmpDir, "dummy-cni")
	if err := os.WriteFile(srcBin, []byte("#!/bin/sh\necho mycni\n"), 0755); err != nil {
		t.Fatalf("failed to write dummy source binary: %v", err)
	}

	dstDir := filepath.Join(tmpDir, "host-opt-cni-bin")
	cfg := Config{
		NodeName:  "test-node",
		CNIBinSrc: srcBin,
		CNIBinDir: dstDir,
	}

	ag, err := New(cfg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	if err := ag.InstallCNIBinary(); err != nil {
		t.Fatalf("InstallCNIBinary failed: %v", err)
	}

	installed := filepath.Join(dstDir, "mycni-cni")
	info, err := os.Stat(installed)
	if err != nil {
		t.Fatalf("installed binary not found: %v", err)
	}
	if info.Mode()&0111 == 0 {
		t.Errorf("expected executable permissions on installed binary, got %v", info.Mode())
	}
}

func TestRenderCNIConfig(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "agent-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	confDir := filepath.Join(tmpDir, "host-etc-cni-netd")
	cfg := Config{
		NodeName:   "worker-1",
		PodCIDR:    "10.244.3.0/24",
		BridgeName: "mycni0",
		MTU:        1450,
		CNIConfDir: confDir,
		CNIDataDir: "/var/lib/cni/mycni",
	}

	ag, err := New(cfg, nil, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	if err := ag.RenderCNIConfig(); err != nil {
		t.Fatalf("RenderCNIConfig failed: %v", err)
	}

	confFile := filepath.Join(confDir, "10-mycni.conf")
	data, err := os.ReadFile(confFile)
	if err != nil {
		t.Fatalf("failed to read rendered config: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("failed to unmarshal rendered config: %v", err)
	}

	if parsed["podCIDR"] != "10.244.3.0/24" {
		t.Errorf("expected podCIDR 10.244.3.0/24, got %v", parsed["podCIDR"])
	}
	if parsed["bridge"] != "mycni0" {
		t.Errorf("expected bridge mycni0, got %v", parsed["bridge"])
	}
	if parsed["mtu"] != float64(1450) {
		t.Errorf("expected mtu 1450, got %v", parsed["mtu"])
	}
}

func TestFetchPodCIDR(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "mycni-worker",
		},
		Spec: corev1.NodeSpec{
			PodCIDR: "10.244.1.0/24",
		},
	}

	fakeClient := fake.NewSimpleClientset(node)
	cfg := Config{
		NodeName: "mycni-worker",
	}

	ag, err := New(cfg, fakeClient, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	cid, err := ag.FetchPodCIDR(context.Background())
	if err != nil {
		t.Fatalf("FetchPodCIDR failed: %v", err)
	}
	if cid != "10.244.1.0/24" {
		t.Errorf("expected 10.244.1.0/24, got %s", cid)
	}
}

func TestReconcileLeases(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "agent-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	_, ipnet, _ := net.ParseCIDR("10.244.1.0/24")
	dataDir := filepath.Join(tmpDir, "data")
	ipamInstance, err := ipam.New(dataDir, ipnet)
	if err != nil {
		t.Fatalf("failed to init IPAM: %v", err)
	}

	// Allocate 2 pods
	ip1, _ := ipamInstance.AllocateWithMetadata("cid-active", "eth0", "default", "pod-active")
	_, _ = ipamInstance.AllocateWithMetadata("cid-stale", "eth0", "default", "pod-stale")

	// Fake K8s only has active pod
	activePod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pod-active",
			Namespace: "default",
		},
		Spec: corev1.PodSpec{
			NodeName: "mycni-worker",
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: ip1.IP.String(),
			ContainerStatuses: []corev1.ContainerStatus{
				{
					ContainerID: "containerd://cid-active",
				},
			},
		},
	}

	fakeClient := fake.NewSimpleClientset(activePod)
	cfg := Config{
		NodeName:   "mycni-worker",
		CNIDataDir: dataDir,
		PodCIDR:    "10.244.1.0/24",
	}

	ag, err := New(cfg, fakeClient, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}
	ag.ipam = ipamInstance

	// Backdate the stale lease so it falls outside the 30s grace window
	leases, _ := ipamInstance.ListDetailedLeases()
	for _, l := range leases {
		if l.ContainerID == "cid-stale" {
			leaseFile := filepath.Join(dataDir, "leases", l.IP.String())
			past := time.Now().Add(-5 * time.Minute).Format(time.RFC3339)
			content := "cid-stale\neth0\ndefault\npod-stale\n" + past + "\n"
			_ = os.WriteFile(leaseFile, []byte(content), 0644)
		}
	}

	if err := ag.ReconcileLeases(context.Background()); err != nil {
		t.Fatalf("ReconcileLeases failed: %v", err)
	}

	remaining, _ := ipamInstance.ListLeases()
	if len(remaining) != 1 {
		t.Errorf("expected exactly 1 active lease remaining, got %d", len(remaining))
	}
	if _, ok := remaining[ip1.IP.String()]; !ok {
		t.Errorf("expected active pod lease %s to remain", ip1.IP.String())
	}
}

// Silence unused variable warning
var _ = io.EOF

type mockBackend struct {
	mu          sync.Mutex
	name        string
	initVtepMAC net.HardwareAddr
	added       []routing.NodeInfo
	removed     []routing.NodeInfo
	notify      chan struct{}
}

func newMockBackend(name string, vtepMAC net.HardwareAddr) *mockBackend {
	return &mockBackend{
		name:        name,
		initVtepMAC: vtepMAC,
		notify:      make(chan struct{}, 16),
	}
}

func (m *mockBackend) Name() string {
	return m.name
}

func (m *mockBackend) Init(local routing.NodeInfo) (routing.NodeInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.initVtepMAC) > 0 {
		local.VtepMAC = m.initVtepMAC
	}
	return local, nil
}

func (m *mockBackend) AddPeer(peer routing.NodeInfo) error {
	m.mu.Lock()
	m.added = append(m.added, peer)
	m.mu.Unlock()
	select {
	case m.notify <- struct{}{}:
	default:
	}
	return nil
}

func (m *mockBackend) RemovePeer(peer routing.NodeInfo) error {
	m.mu.Lock()
	m.removed = append(m.removed, peer)
	m.mu.Unlock()
	select {
	case m.notify <- struct{}{}:
	default:
	}
	return nil
}

func (m *mockBackend) snapshotAdded() []routing.NodeInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]routing.NodeInfo, len(m.added))
	copy(out, m.added)
	return out
}

func (m *mockBackend) snapshotRemoved() []routing.NodeInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]routing.NodeInfo, len(m.removed))
	copy(out, m.removed)
	return out
}

func waitForCondition(t *testing.T, notify <-chan struct{}, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		if cond() {
			return
		}
		select {
		case <-notify:
		case <-deadline.C:
			if !cond() {
				t.Fatalf("timed out after %v waiting for condition", timeout)
			}
			return
		}
	}
}

func TestAgentAutoMTUAndBackendValidation(t *testing.T) {
	agDirect, err := New(Config{NodeName: "n1", Backend: "", MTU: 0}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error for default backend: %v", err)
	}
	if agDirect.cfg.Backend != "direct" || agDirect.cfg.MTU != 1500 {
		t.Errorf("expected backend=direct mtu=1500, got backend=%q mtu=%d", agDirect.cfg.Backend, agDirect.cfg.MTU)
	}

	confDir := t.TempDir()
	agVXLAN, err := New(Config{
		NodeName:   "n2",
		PodCIDR:    "10.244.1.0/24",
		Backend:    "vxlan",
		MTU:        0,
		CNIConfDir: confDir,
		CNIDataDir: "/var/lib/cni/mycni",
	}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error for vxlan backend: %v", err)
	}
	if agVXLAN.cfg.Backend != "vxlan" || agVXLAN.cfg.MTU != 1450 {
		t.Errorf("expected backend=vxlan mtu=1450, got backend=%q mtu=%d", agVXLAN.cfg.Backend, agVXLAN.cfg.MTU)
	}
	if err := agVXLAN.RenderCNIConfig(); err != nil {
		t.Fatalf("RenderCNIConfig failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(confDir, "10-mycni.conf"))
	if err != nil {
		t.Fatalf("failed to read rendered config: %v", err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("failed to parse rendered config: %v", err)
	}
	if parsed["mtu"] != float64(1450) {
		t.Errorf("expected rendered CNI config mtu=1450, got %v", parsed["mtu"])
	}

	agCustomMTU, err := New(Config{NodeName: "n3", Backend: "vxlan", MTU: 1400}, nil, nil)
	if err != nil {
		t.Fatalf("unexpected error for custom MTU: %v", err)
	}
	if agCustomMTU.cfg.MTU != 1400 {
		t.Errorf("expected explicit mtu 1400 to be preserved, got %d", agCustomMTU.cfg.MTU)
	}

	if _, err := New(Config{NodeName: "n4", Backend: "invalid"}, nil, nil); err == nil {
		t.Error("expected error for invalid backend")
	}
}

func TestInitRoutingAnnotatesVtepMAC(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "mycni-control-plane"},
		Spec:       corev1.NodeSpec{PodCIDR: "10.244.0.0/24"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.2"}},
		},
	}

	fakeClient := fake.NewSimpleClientset(node)
	ag, err := New(Config{NodeName: "mycni-control-plane", Backend: "vxlan"}, fakeClient, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	mac, _ := net.ParseMAC("02:42:ac:12:00:02")
	ag.SetBackend(newMockBackend("vxlan", mac))

	if err := ag.InitRouting(context.Background()); err != nil {
		t.Fatalf("InitRouting failed: %v", err)
	}

	updated, err := fakeClient.CoreV1().Nodes().Get(context.Background(), "mycni-control-plane", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get node: %v", err)
	}
	if got := updated.Annotations[routing.AnnotationVtepMAC]; got != "02:42:ac:12:00:02" {
		t.Errorf("expected annotation %s=02:42:ac:12:00:02, got %q", routing.AnnotationVtepMAC, got)
	}
}

func TestWatchNodesDispatchesToBackend(t *testing.T) {
	selfNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "mycni-worker"},
		Spec:       corev1.NodeSpec{PodCIDR: "10.244.1.0/24"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.3"}},
		},
	}
	peerNode := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "mycni-worker2"},
		Spec:       corev1.NodeSpec{PodCIDR: "10.244.2.0/24"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.4"}},
		},
	}

	fakeClient := fake.NewSimpleClientset(selfNode, peerNode)
	ag, err := New(Config{NodeName: "mycni-worker", Backend: "vxlan"}, fakeClient, nil)
	if err != nil {
		t.Fatalf("failed to create agent: %v", err)
	}

	mb := newMockBackend("vxlan", nil)
	ag.SetBackend(mb)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := ag.WatchNodes(ctx); err != nil {
		t.Fatalf("WatchNodes failed: %v", err)
	}

	waitForCondition(t, mb.notify, 2*time.Second, func() bool {
		for _, p := range mb.snapshotAdded() {
			if p.Name == "mycni-worker2" {
				return true
			}
		}
		return false
	})

	currentPeer, err := fakeClient.CoreV1().Nodes().Get(ctx, "mycni-worker2", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("failed to get peer node: %v", err)
	}
	updatedPeer := currentPeer.DeepCopy()
	if updatedPeer.Annotations == nil {
		updatedPeer.Annotations = map[string]string{}
	}
	updatedPeer.Annotations[routing.AnnotationVtepMAC] = "02:42:ac:12:00:04"
	if _, err := fakeClient.CoreV1().Nodes().Update(ctx, updatedPeer, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("failed to update peer node: %v", err)
	}

	waitForCondition(t, mb.notify, 2*time.Second, func() bool {
		for _, p := range mb.snapshotAdded() {
			if p.Name == "mycni-worker2" && p.VtepMAC.String() == "02:42:ac:12:00:04" {
				return true
			}
		}
		return false
	})

	if err := fakeClient.CoreV1().Nodes().Delete(ctx, "mycni-worker2", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("failed to delete peer node: %v", err)
	}

	waitForCondition(t, mb.notify, 2*time.Second, func() bool {
		for _, p := range mb.snapshotRemoved() {
			if p.Name == "mycni-worker2" {
				return true
			}
		}
		return false
	})

	for _, p := range mb.snapshotAdded() {
		if p.Name == "mycni-worker" {
			t.Errorf("AddPeer should never be called for local node %q", p.Name)
		}
	}
	for _, p := range mb.snapshotRemoved() {
		if p.Name == "mycni-worker" {
			t.Errorf("RemovePeer should never be called for local node %q", p.Name)
		}
	}
}

