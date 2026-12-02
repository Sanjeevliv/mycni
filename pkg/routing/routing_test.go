package routing

import (
	"net"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestExtractNodeInfo(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1"},
		Spec:       corev1.NodeSpec{PodCIDR: "10.244.1.0/24"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{
				{Type: corev1.NodeHostName, Address: "worker-1"},
				{Type: corev1.NodeInternalIP, Address: "172.18.0.3"},
			},
		},
	}

	info, ok := ExtractNodeInfo(node)
	if !ok {
		t.Fatal("expected ExtractNodeInfo to succeed")
	}
	if info.Name != "worker-1" || info.NodeIP.String() != "172.18.0.3" || info.PodCIDR.String() != "10.244.1.0/24" {
		t.Fatalf("unexpected NodeInfo: %+v", info)
	}

	if _, ok := ExtractNodeInfo(nil); ok {
		t.Error("expected false for nil node")
	}

	noCIDR := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "no-cidr"},
		Status: corev1.NodeStatus{
			Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.4"}},
		},
	}
	if _, ok := ExtractNodeInfo(noCIDR); ok {
		t.Error("expected false for node without PodCIDR")
	}

	noIP := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "no-ip"},
		Spec:       corev1.NodeSpec{PodCIDR: "10.244.2.0/24"},
	}
	if _, ok := ExtractNodeInfo(noIP); ok {
		t.Error("expected false for node without InternalIP")
	}
}

func TestExtractNodeInfoVtepMAC(t *testing.T) {
	baseNode := func(annotations map[string]string) *corev1.Node {
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:        "worker-1",
				Annotations: annotations,
			},
			Spec: corev1.NodeSpec{PodCIDR: "10.244.1.0/24"},
			Status: corev1.NodeStatus{
				Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.3"}},
			},
		}
	}

	info, ok := ExtractNodeInfo(baseNode(map[string]string{AnnotationVtepMAC: "02:42:ac:12:00:03"}))
	if !ok {
		t.Fatal("expected ExtractNodeInfo to succeed with valid VTEP MAC")
	}
	if info.VtepMAC.String() != "02:42:ac:12:00:03" {
		t.Errorf("expected VtepMAC 02:42:ac:12:00:03, got %v", info.VtepMAC)
	}

	info, ok = ExtractNodeInfo(baseNode(nil))
	if !ok {
		t.Fatal("expected ExtractNodeInfo to succeed without VTEP MAC annotation")
	}
	if info.VtepMAC != nil {
		t.Errorf("expected nil VtepMAC when annotation is missing, got %v", info.VtepMAC)
	}

	info, ok = ExtractNodeInfo(baseNode(map[string]string{AnnotationVtepMAC: "not-a-mac"}))
	if !ok {
		t.Fatal("expected ExtractNodeInfo to succeed when VTEP MAC annotation is malformed")
	}
	if info.VtepMAC != nil {
		t.Errorf("expected nil VtepMAC when annotation is malformed, got %v", info.VtepMAC)
	}
}

func TestVtepIP(t *testing.T) {
	_, cidr1, _ := net.ParseCIDR("10.244.1.0/24")
	if got := VtepIP(cidr1); got == nil || got.String() != "10.244.1.0" {
		t.Errorf("expected 10.244.1.0, got %v", got)
	}

	ipHost := net.ParseIP("10.244.2.5").To4()
	cidr2 := &net.IPNet{IP: ipHost, Mask: net.CIDRMask(24, 32)}
	if got := VtepIP(cidr2); got == nil || got.String() != "10.244.2.0" {
		t.Errorf("expected 10.244.2.0, got %v", got)
	}

	if got := VtepIP(nil); got != nil {
		t.Errorf("expected nil for nil CIDR, got %v", got)
	}
}

func TestPeerVXLANParams(t *testing.T) {
	_, cidr, _ := net.ParseCIDR("10.244.2.0/24")
	mac, _ := net.ParseMAC("02:42:ac:12:00:04")
	nodeIP := net.ParseIP("172.18.0.4").To4()

	vtepIP, vtepMAC, outNodeIP, ready, err := PeerVXLANParams(NodeInfo{
		Name:    "worker-2",
		NodeIP:  nodeIP,
		PodCIDR: cidr,
		VtepMAC: mac,
	})
	if err != nil || !ready {
		t.Fatalf("expected ready=true, err=nil; got ready=%v, err=%v", ready, err)
	}
	if vtepIP.String() != "10.244.2.0" || vtepMAC.String() != "02:42:ac:12:00:04" || outNodeIP.String() != "172.18.0.4" {
		t.Errorf("unexpected params: vtepIP=%v vtepMAC=%v nodeIP=%v", vtepIP, vtepMAC, outNodeIP)
	}

	_, _, _, ready, err = PeerVXLANParams(NodeInfo{
		Name:    "worker-2",
		NodeIP:  nodeIP,
		PodCIDR: cidr,
	})
	if err != nil || ready {
		t.Fatalf("expected ready=false, err=nil when VtepMAC missing; got ready=%v, err=%v", ready, err)
	}

	if _, _, _, _, err := PeerVXLANParams(NodeInfo{Name: "bad", NodeIP: nodeIP}); err == nil {
		t.Error("expected error when PodCIDR is missing")
	}
	if _, _, _, _, err := PeerVXLANParams(NodeInfo{Name: "bad", PodCIDR: cidr}); err == nil {
		t.Error("expected error when NodeIP is missing")
	}
}

func TestNewBackend(t *testing.T) {
	cases := []struct {
		name     string
		wantName string
		wantErr  bool
	}{
		{name: "", wantName: "direct"},
		{name: "direct", wantName: "direct"},
		{name: "vxlan", wantName: "vxlan"},
		{name: "bgp", wantErr: true},
	}

	for _, tc := range cases {
		b, err := NewBackend(tc.name, 0)
		if tc.wantErr {
			if err == nil {
				t.Errorf("NewBackend(%q): expected error, got nil", tc.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("NewBackend(%q): unexpected error: %v", tc.name, err)
			continue
		}
		if b.Name() != tc.wantName {
			t.Errorf("NewBackend(%q).Name() = %q, want %q", tc.name, b.Name(), tc.wantName)
		}
	}
}
