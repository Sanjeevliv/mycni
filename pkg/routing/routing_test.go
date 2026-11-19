package routing

import (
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
