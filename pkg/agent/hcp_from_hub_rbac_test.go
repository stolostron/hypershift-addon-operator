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
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func Test_ensureHCPFromHubProxyRBAC_WhenRemoteHostingCluster_ItShouldBindHubManagerSA(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	log, err := zap.NewDevelopment()
	require.NoError(t, err)

	c := &AddonStatusController{
		spokeClient:      cl,
		log:              zapr.NewLogger(log),
		clusterName:      "yikim-hosting",
		localClusterName: util.LocalClusterName,
	}
	require.NoError(t, c.ensureHCPFromHubProxyRBAC(context.Background()))

	crb := &rbacv1.ClusterRoleBinding{}
	require.NoError(t, cl.Get(context.Background(),
		types.NamespacedName{Name: util.HCPFromHubProxyClusterRoleBinding}, crb))
	assert.Equal(t, util.ACMHCPHostingAdminClusterRole, crb.RoleRef.Name)
	require.Len(t, crb.Subjects, 1)
	assert.Equal(t, util.HubManagerClusterProxyUser(), crb.Subjects[0].Name)
	assert.Equal(t, rbacv1.UserKind, crb.Subjects[0].Kind)
}

func Test_ensureHCPFromHubProxyRBAC_WhenLocalCluster_ItShouldSkip(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, rbacv1.AddToScheme(scheme))
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	log, err := zap.NewDevelopment()
	require.NoError(t, err)

	c := &AddonStatusController{
		spokeClient:      cl,
		log:              zapr.NewLogger(log),
		clusterName:      util.LocalClusterName,
		localClusterName: util.LocalClusterName,
	}
	require.NoError(t, c.ensureHCPFromHubProxyRBAC(context.Background()))

	crb := &rbacv1.ClusterRoleBinding{}
	err = cl.Get(context.Background(),
		types.NamespacedName{Name: util.HCPFromHubProxyClusterRoleBinding}, crb)
	assert.Error(t, err)
}
