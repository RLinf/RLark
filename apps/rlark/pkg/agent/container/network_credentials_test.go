package container

import (
	"testing"

	listers "github.com/rlinf/rlark/api/kubeclients/listers/rlark.io/v1alpha1"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/cache"
)

func TestDomainSSHRelayRejectsMissingCredentials(t *testing.T) {
	for _, material := range [][2]string{{"", ""}, {"", "private-key"}, {"certificate", ""}, {" \n", "private-key"}} {
		t.Run(material[0]+"/"+material[1], func(t *testing.T) {
			indexer := cache.NewIndexer(cache.MetaNamespaceKeyFunc, cache.Indexers{cache.NamespaceIndex: cache.MetaNamespaceIndexFunc})
			require.NoError(t, indexer.Add(&rlark.DomainPeer{
				ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: "rlark-a"},
				Spec: rlark.DomainPeerSpec{
					Cert: material[0], Key: material[1],
					Pods: []rlark.DomainPodInfo{{Name: "target", Node: "node-b", IP: "10.0.0.2", GlobalNamespace: "rlark-b"}},
				},
			}))
			// A nil manager ensures rejection happens before dialer construction.
			adapter := &containerNetworkAdapter{globalNamespace: "rlark-a", domainPeerLister: listers.NewDomainPeerLister(indexer)}
			dial, err := adapter.GetContainerNetworkDial(t.Context(), &containerNetworkCred{DomainID: "d"}, "target", nil)
			require.ErrorContains(t, err, "SSH credentials are missing")
			require.Nil(t, dial)
		})
	}
}
