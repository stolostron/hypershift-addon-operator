package util

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

const (
	DefaultHypershiftAddonImage = "quay.io/stolostron/hypershift-addon-operator:latest"

	DefaultHypershiftOperatorImage = "quay.io/hypershift/hypershift-operator:latest"

	DefaultKubeRbacProxyImage = "registry.redhat.io/openshift4/ose-kube-rbac-proxy:v4.10"

	// AgentInstallationNamespace is the namespace on the managed cluster to install the addon agent.
	AgentInstallationNamespace = "open-cluster-management-agent-addon"

	// LocalClusterName is the well-known ManagedCluster name for the hub itself.
	LocalClusterName = "local-cluster"

	// Hub manager ServiceAccount used by the HCP proxy. cluster-proxy maps a hub
	// SA token on a remote spoke to User cluster:hub:system:serviceaccount:<ns>:<name>.
	HubManagerServiceAccountNamespace = "multicluster-engine"
	HubManagerServiceAccountName      = "hypershift-addon-manager-sa"

	// HCPFromHubProxyClusterRoleBinding is created on remote hosting clusters so
	// cluster-proxy hub-token impersonation of the hub manager SA can read/write
	// HostedCluster resources (HCP proxy cannot send Impersonate-* to remote spokes).
	HCPFromHubProxyClusterRoleBinding = "hypershift-addon-hcp-from-hub"

	// ACMHCPHostingAdminClusterRole is the fine-grained ACM role (multicluster-role-assignment)
	// for from-hub / HCP proxy on hosting clusters.
	ACMHCPHostingAdminClusterRole = "acm-hcp-hosting:admin"

	MulticlusterEnginePullSecret = "open-cluster-management-image-pull-credentials"

	HypershiftDownstreamOverride = "hypershift-operator-imagestream"
	HypershiftOverrideKey        = "imagestream"
	AddonControllerName          = "hypershift-addon"
	AddonStatusControllerName    = "hypershift-addon-status"
	AutoImportControllerName     = "auto-import"
	DiscoveryAgentName           = "discovery-agent"
	ExternalSecretControllerName = "external-secret"
	AgentDeploymentName          = "hypershift-addon-agent"
	LabelAgentName               = "label-agent"

	HypershiftOverrideImagesCM = "hypershift-override-images"
	ImageUpgradeControllerName = "hypershift-image-upgrade"
	HypershiftInstallFlagsCM   = "hypershift-operator-install-flags"

	HCPSizingBaselineCM = "hcp-sizing-baseline"

	HypershiftOperatorNamespace       = "hypershift"
	HypershiftOperatorName            = "operator"
	HypershiftOperatorExternalDNSName = "external-dns"
	HypershiftOperatorPullSecret      = "ho-pull-secret"

	// Labels for resources to reference the Hosted Cluster
	HypershiftClusterNameLabel           = "hypershiftdeployments.cluster.open-cluster-management.io/cluster-name"
	HypershiftHostingNamespaceLabel      = "hypershiftdeployments.cluster.open-cluster-management.io/hosting-namespace"
	HypershiftOperatorNoMCEAnnotationKey = "hypershift.open-cluster-management.io/not-by-mce"
	HostedClusterNameLabel               = "hypershift.open-cluster-management.io/hc-name"
	HostedClusterNamespaceLabel          = "hypershift.open-cluster-management.io/hc-namespace"

	// ImageStream image names
	ImageStreamAwsCapiProvider      = "cluster-api-provider-aws"
	ImageStreamAzureCapiProvider    = "cluster-api-provider-azure"
	ImageStreamKubevertCapiProvider = "cluster-api-provider-kubevirt"
	ImageStreamKonnectivity         = "apiserver-network-proxy"
	ImageStreamAwsEncyptionProvider = "aws-encryption-provider"
	ImageStreamClusterApi           = "cluster-api"
	ImageStreamAgentCapiProvider    = "cluster-api-provider-agent"
	ImageStreamHypershiftOperator   = "hypershift-operator"

	HypershiftBucketSecretName       = "hypershift-operator-oidc-provider-s3-credentials"
	HypershiftPrivateLinkSecretName  = "hypershift-operator-private-link-credentials"
	HypershiftAzurePrivateSecretName = "hypershift-operator-azure-credentials"
	HypershiftExternalDNSSecretName  = "hypershift-operator-external-dns-credentials"
	ManagedClusterAnnoKey            = "cluster.open-cluster-management.io/managedcluster-name"

	// HyperShift install job
	HypershiftInstallJobName           = "hypershift-install-job-"
	HypershiftInstallJobServiceAccount = "hypershift-addon-agent-sa"
	HypershiftInstallJobVolume         = "hypershift-imagestream-volume"
	HypershiftInstallJobImageStream    = "hypershift-install-job-imagestream"

	// Hypershift Operator Deployment env vars for images
	HypershiftEnvVarImageAwsCapiProvider      = "IMAGE_AWS_CAPI_PROVIDER"
	HypershiftEnvVarImageAzureCapiProvider    = "IMAGE_AZURE_CAPI_PROVIDER"
	HypershiftEnvVarImageKubevertCapiProvider = "IMAGE_KUBEVIRT_CAPI_PROVIDER"
	HypershiftEnvVarImageKonnectivity         = "IMAGE_KONNECTIVITY"
	HypershiftEnvVarImageAwsEncyptionProvider = "IMAGE_AWS_ENCRYPTION_PROVIDER"
	HypershiftEnvVarImageClusterApi           = "IMAGE_CLUSTER_API"
	HypershiftEnvVarImageAgentCapiProvider    = "IMAGE_AGENT_CAPI_PROVIDER"

	// AddOnPlacementScore resource name
	HostedClusterScoresResourceName = "hosted-clusters-score"
	// AddOnPlacementScore score name
	HostedClusterScoresScoreName = "hostedClustersCount"

	// Default xaximum hosted cluster count on a hosting cluster
	DefaultMaxHostedClusterCount = 80
	// Default threshold hosted cluster count on a hosting cluster
	DefaultThresholdHostedClusterCount = 60

	// Full HC cluster claim metrics label
	MetricsLabelFullClusterClaim = "full-hc"
	// Zero HC cluster claim metrics label
	MetricsLabelZeroClusterClaim = "zero-hc"
	// Threshold HC cluster claim metrics label
	MetricsLabelThresholdClusterClaim = "threshold-hc"
)

// HubManagerClusterProxyUser is the spoke User name cluster-proxy uses when a hub
// ServiceAccount token is hub-TokenReviewed for a remote managed cluster.
// hubNamespace is the MultiClusterEngine target namespace (defaults to multicluster-engine).
func HubManagerClusterProxyUser(hubNamespace string) string {
	if hubNamespace == "" {
		hubNamespace = HubManagerServiceAccountNamespace
	}
	return "cluster:hub:system:serviceaccount:" + hubNamespace + ":" + HubManagerServiceAccountName
}

// GenerateClientConfigFromSecret generate a client config from a given secret
func GenerateClientConfigFromSecret(secret *corev1.Secret) (*rest.Config, error) {
	var err error
	var config *clientcmdapi.Config

	if kubeconfig, ok := secret.Data["kubeconfig"]; ok {
		config, err = clientcmd.Load(kubeconfig)
		if err != nil {
			return nil, err
		}
	}

	if config == nil {
		return nil, fmt.Errorf("kubeconfig or token and server are missing")
	}

	return clientcmd.NewDefaultClientConfig(*config, &clientcmd.ConfigOverrides{}).ClientConfig()
}
