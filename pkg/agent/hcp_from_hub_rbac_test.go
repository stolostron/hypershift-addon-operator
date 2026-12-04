package agent

import (
	"context"
	"testing"

	"github.com/go-logr/zapr"
	"github.com/stolostron/hypershift-addon-operator/pkg/util"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func Test_ensureHCPFromHubProxyRBAC_WhenRemoteHostingCluster_ItShouldBindHubManagerSA(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme), "failed to add rbac scheme")
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	log, err := zap.NewDevelopment()
	require.NoError(t, err, "failed to create logger")

	c := &AddonStatusController{
		spokeClient:         cl,
		log:                 zapr.NewLogger(log),
		clusterName:         "yikim-hosting",
		localClusterName:    util.LocalClusterName,
		hubManagerNamespace: "my-mce-ns",
	}
	require.NoError(t, c.ensureHCPFromHubProxyRBAC(context.Background()),
		"expected ensureHCPFromHubProxyRBAC to succeed on a remote hosting cluster")

	crb := &rbacv1.ClusterRoleBinding{}
	require.NoError(t, cl.Get(context.Background(),
		types.NamespacedName{Name: util.HCPFromHubProxyClusterRoleBinding}, crb),
		"expected hypershift-addon-hcp-from-hub ClusterRoleBinding to exist")
	assert.Equal(t, util.ACMHCPHostingAdminClusterRole, crb.RoleRef.Name,
		"binding must use acm-hcp-hosting:admin")
	require.Len(t, crb.Subjects, 1, "binding must have one subject")
	assert.Equal(t, util.HubManagerClusterProxyUser("my-mce-ns"), crb.Subjects[0].Name,
		"subject must use the hub manager namespace")
	assert.Equal(t, rbacv1.UserKind, crb.Subjects[0].Kind, "subject kind must be User")

	require.NoError(t, deleteHCPFromHubProxyRBAC(context.Background(), cl),
		"expected deleteHCPFromHubProxyRBAC to succeed")
	err = cl.Get(context.Background(),
		types.NamespacedName{Name: util.HCPFromHubProxyClusterRoleBinding}, crb)
	assert.True(t, apierrors.IsNotFound(err), "ClusterRoleBinding should be removed on cleanup")
}

func Test_ensureHCPFromHubProxyRBAC_WhenLocalCluster_ItShouldSkip(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme), "failed to add rbac scheme")
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	log, err := zap.NewDevelopment()
	require.NoError(t, err, "failed to create logger")

	c := &AddonStatusController{
		spokeClient:      cl,
		log:              zapr.NewLogger(log),
		clusterName:      util.LocalClusterName,
		localClusterName: util.LocalClusterName,
	}
	require.NoError(t, c.ensureHCPFromHubProxyRBAC(context.Background()),
		"expected ensureHCPFromHubProxyRBAC to skip local-cluster without error")

	crb := &rbacv1.ClusterRoleBinding{}
	err = cl.Get(context.Background(),
		types.NamespacedName{Name: util.HCPFromHubProxyClusterRoleBinding}, crb)
	assert.True(t, apierrors.IsNotFound(err), "local-cluster must not create the remote proxy binding")
}
