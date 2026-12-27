package teammemberships

import (
	"testing"

	p "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/datastore"
	"github.com/portainer/portainer/api/kubernetes/cli"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kfake "k8s.io/client-go/kubernetes/fake"
)

func TestReconcileInheritedKubernetesGrant(t *testing.T) {
	_, store := datastore.MustNewTestStore(t, true, true)
	ep := &p.Endpoint{ID: 7, Type: p.AgentOnKubernetesEnvironment, GroupID: 8}
	require.NoError(t, store.Endpoint().Create(ep))
	require.NoError(t, store.EndpointGroup().Update(8, &p.EndpointGroup{ID: 8, TeamAccessPolicies: p.TeamAccessPolicies{3: {RoleID: 1}}}))
	const name = "portainer-crb-user"
	client := kfake.NewSimpleClientset(&rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: cli.UserServiceAccountName(2, "test"), Namespace: "portainer"}},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "cluster-admin"},
	})
	h := &Handler{DataStore: store, K8sClientFactory: cli.NewTestClientFactory(ep.ID, cli.NewTestKubeClient(client))}
	h.ReconcileMemberships(2, 4)
	require.Empty(t, client.Actions(), "unrelated membership must not contact Kubernetes")
	h.ReconcileMemberships(2, 3)
	binding, err := client.RbacV1().ClusterRoleBindings().Get(t.Context(), name, metav1.GetOptions{})
	require.NoError(t, err)
	require.Empty(t, binding.Subjects)
}
