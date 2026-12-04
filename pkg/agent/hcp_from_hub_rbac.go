package agent

import (
	"context"
	"strings"

	"github.com/stolostron/hypershift-addon-operator/pkg/util"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// ensureHCPFromHubProxyRBAC grants the hub HCP proxy ServiceAccount (as mapped by
// cluster-proxy on a remote spoke) the acm-hcp-hosting:admin ClusterRole.
//
// That ClusterRole is installed on spokes by multicluster-role-assignment fine-grained RBAC.
//
// cluster-proxy service-proxy impersonates
// cluster:hub:system:serviceaccount:<hub-ns>:<sa> when the request has no
// Impersonate-* headers. The HCP proxy must omit those headers for remote
// hosting clusters (hub tokens are not valid on the spoke). This binding is
// skipped on local-cluster, where Impersonate-* still applies.
func (c *AddonStatusController) ensureHCPFromHubProxyRBAC(ctx context.Context) error {
	if strings.EqualFold(c.clusterName, c.localClusterName) ||
		strings.EqualFold(c.clusterName, util.LocalClusterName) {
		return nil
	}

	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: util.HCPFromHubProxyClusterRoleBinding,
		},
	}
	_, err := controllerutil.CreateOrUpdate(ctx, c.spokeClient, crb, func() error {
		crb.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     util.ACMHCPHostingAdminClusterRole,
		}
		crb.Subjects = []rbacv1.Subject{
			{
				APIGroup: rbacv1.GroupName,
				Kind:     rbacv1.UserKind,
				Name:     util.HubManagerClusterProxyUser(c.hubManagerNamespace),
			},
		}
		return nil
	})
	return err
}

// deleteHCPFromHubProxyRBAC removes the remote-spoke binding created by ensureHCPFromHubProxyRBAC.
func deleteHCPFromHubProxyRBAC(ctx context.Context, spokeClient client.Client) error {
	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: util.HCPFromHubProxyClusterRoleBinding},
	}
	if err := spokeClient.Delete(ctx, crb); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}
