package install

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v2"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	imageapi "github.com/openshift/api/image/v1"
	hyperv1beta1 "github.com/openshift/hypershift/api/hypershift/v1beta1"

	"github.com/stolostron/hypershift-addon-operator/pkg/metrics"
	"github.com/stolostron/hypershift-addon-operator/pkg/util"
)

var (
	hypershiftOperatorKey = types.NamespacedName{
		Name:      util.HypershiftOperatorName,
		Namespace: util.HypershiftOperatorNamespace,
	}

	externalDNSOperatorKey = types.NamespacedName{
		Name:      util.HypershiftOperatorExternalDNSName,
		Namespace: util.HypershiftOperatorNamespace,
	}
)

const (
	flagHypershiftImage       = "--hypershift-image"
	flagImageRefs             = "--image-refs"
	flagNamespace             = "--namespace"
	flagOIDCS3BucketName      = "--oidc-storage-provider-s3-bucket-name"
	flagOIDCS3Region          = "--oidc-storage-provider-s3-region"
	flagOIDCS3Secret          = "--oidc-storage-provider-s3-secret"      // #nosec G101 -- CLI flag, not a credential
	flagOIDCS3Credentials     = "--oidc-storage-provider-s3-credentials" // #nosec G101 -- CLI flag, not a credential
	flagPullSecret            = "--pull-secret"
	flagAdditionalTrustBundle = "--additional-trust-bundle"
	flagAWSPrivateSecret      = "--aws-private-secret" // #nosec G101 -- CLI flag, not a credential
	flagAWSPrivateRegion      = "--aws-private-region"
	flagAzurePrivateSecret    = "--azure-private-secret"
	flagExternalDNSSecret     = "--external-dns-secret" // #nosec G101 -- CLI flag, not a credential
	flagExternalDNSDomain     = "--external-dns-domain-filter"
	flagExternalDNSProvider   = "--external-dns-provider"
	flagExternalDNSTxtOwner   = "--external-dns-txt-owner-id"
)

func (c *UpgradeController) RunHypershiftCmdWithRetires(
	ctx context.Context, attempts int, sleep time.Duration, f func(context.Context) error) error {
	var err error
	for i := attempts; i > 0; i-- {
		err = f(ctx)

		if err == nil {
			return nil
		}

		c.log.Error(err, "failed to run hypershift cmd")

		// Add some randomness to prevent creating a Thundering Herd
		jitter := time.Duration(getRandInt(int64(sleep)))
		sleep = sleep + jitter/2
		time.Sleep(sleep)

		sleep = 2 * sleep

	}

	return fmt.Errorf(
		"failed to install the hypershift operator and apply its crd after %v retires, err: %w",
		attempts,
		err,
	)
}

func getRandInt(m int64) int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(m))
	if err != nil {
		return m
	}

	return n.Int64()
}

func (c *UpgradeController) runHypershiftRender(
	ctx context.Context,
	args []string,
) ([]unstructured.Unstructured, error) {
	out := []unstructured.Unstructured{}
	if c.hypershiftInstallExecutor == nil {
		return out, fmt.Errorf("failed to run hypershift cmd, no install executor specified")
	}

	renderTemplate, err := c.hypershiftInstallExecutor.Execute(ctx, args)
	if err != nil {
		return out, err
	}

	d := map[string]interface{}{}
	if err := json.Unmarshal(renderTemplate, &d); err != nil {
		return out, fmt.Errorf("failed to Unmarshal, err: %w", err) // this is likely an unrecoverable
	}

	items, ok := d["items"].([]interface{})
	if !ok {
		return out, fmt.Errorf("failed to Unmarshal template items")
	}

	for _, item := range items {
		u := unstructured.Unstructured{}

		v, ok := item.(map[string]interface{})
		if !ok {
			return out, fmt.Errorf("failed to type assert an item: %v", item)
		}

		u.SetUnstructuredContent(v)

		out = append(out, u)
	}

	return out, nil
}

func (c *UpgradeController) RunHypershiftCleanup(ctx context.Context) error {
	c.log.Info("enter RunHypershiftCleanup")
	defer c.log.Info("exit RunHypershiftCleanup")

	if !c.isHypershiftOperatorByMCE(ctx) {
		c.log.Info("skip deletion of the hypershift operator, not managed by mce")
		return nil
	}

	hasHCs, err := c.hasHostedClusters(ctx)
	if err != nil {
		c.log.Error(err, "failed to list the hostedclusters")
		return err
	}
	if hasHCs {
		c.log.Info("skip deletion of the hypershift operator, there are existing HostedClusters")
		return nil
	}

	args := []string{
		"render",
		flagHypershiftImage, c.operatorImage,
		flagNamespace, hypershiftOperatorKey.Namespace,
		"--format", "json",
	}

	items, err := c.runHypershiftRender(ctx, args)
	if err != nil {
		return err
	}

	for _, item := range items {
		item := item
		if err := c.spokeUncachedClient.Delete(ctx, &item); err != nil && !apierrors.IsNotFound(err) {
			c.log.Error(err, fmt.Sprintf("failed to delete %s, %s", item.GetKind(), client.ObjectKeyFromObject(&item)))
		}
	}

	return nil
}

func (c *UpgradeController) RunHypershiftOperatorInstallOnAgentStartup(ctx context.Context) error {
	c.log.Info("enter RunHypershiftOperatorInstallOnAgentStartup")
	defer c.log.Info("exit RunHypershiftOperatorInstallOnAgentStartup")

	return c.runHypershiftInstall(ctx, true)
}

func (c *UpgradeController) RunHypershiftOperatorUpdate(ctx context.Context) error {
	c.log.Info("enter RunHypershiftOperatorUpdate")
	defer c.log.Info("exit RunHypershiftOperatorUpdate")

	return c.runHypershiftInstall(ctx, false)
}

func (c *UpgradeController) runHypershiftInstall(ctx context.Context, controllerStartup bool) error {
	err, ok, operatorDeployment := c.operatorUpgradable(ctx)

	if err != nil {
		return err
	} else if !ok {
		c.log.Info("hypershift operator exists but not deployed by addon, skip update")
		return nil
	}

	// Initially set this to zero to indicate that the AWS S3 bucket secret is not used for the operator installation
	metrics.IsAWSS3BucketSecretConfigured.Set(0)

	// If the hypershift operator installation already exists and it is a controller initial start up,
	// we need to check if the operator re-installation is necessary by comparing the operator images.
	// If the hypershift operator installation failed in the previous attempt, no checking. We need to
	// install again.
	// For now, assume that secrets did not change (MCE upgrade or pod re-cycle scenarios)
	// If controllerStartup = false, we are here because the image override configmap
	// or some operator secrets have changed. No check required.
	reinstallCheckRequired := (operatorDeployment != nil) && controllerStartup && !c.installfailed

	c.log.Info("reinstallCheckRequired = " + strconv.FormatBool(reinstallCheckRequired))

	// Seed the hypershift namespace, the uninstall will remove this namespace.
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: hypershiftOperatorKey.Namespace}}
	if err := c.spokeUncachedClient.Get(ctx, client.ObjectKeyFromObject(ns), ns); err != nil {
		if apierrors.IsNotFound(err) {
			if err := c.spokeUncachedClient.Create(ctx, ns); err != nil {
				return err
			}
			// If the hypershift operator namespace does not exist, this is the initial installation.
			reinstallCheckRequired = false
		} else {
			return err
		}
	}

	// Copy image pull secret to the HyperShift namespace
	if c.pullSecret != "" {
		if err := c.ensurePullSecret(ctx); err != nil {
			return fmt.Errorf("failed to deploy pull secret to hypershift namespace, err: %w", err)
		}
	}

	awsPlatform := false
	oidcBucket := true
	privateLinkCreds := true
	azurePrivateCreds := true

	//Attempt to retrieve oidc bucket secret
	bucketSecretKey := types.NamespacedName{Name: util.HypershiftBucketSecretName, Namespace: c.clusterName}
	se := &corev1.Secret{}
	if err := c.hubClient.Get(ctx, bucketSecretKey, se); err != nil {
		c.log.Info(fmt.Sprintf("bucket secret(%s) not found on the hub.", bucketSecretKey))

		oidcBucket = false
	}

	// cache the bucket secret for comparison againt the hub's to detect any change
	c.bucketSecret = *se

	//Attempt to retrieve private link creds
	privateSecretKey := types.NamespacedName{Name: util.HypershiftPrivateLinkSecretName, Namespace: c.clusterName}
	spl := &corev1.Secret{}
	if err := c.hubClient.Get(ctx, privateSecretKey, spl); err != nil {
		c.log.Info(fmt.Sprintf("private link secret(%s) not found on the hub.", privateSecretKey))

		privateLinkCreds = false
	}
	// cache the private link secret for comparison againt the hub's to detect any change
	c.privateLinkSecret = *spl

	// Attempt to retrieve Azure private credentials
	azurePrivateSecretKey := types.NamespacedName{Name: util.HypershiftAzurePrivateSecretName, Namespace: c.clusterName}
	sAzurePrivate := &corev1.Secret{}
	if err := c.hubClient.Get(ctx, azurePrivateSecretKey, sAzurePrivate); err != nil {
		c.log.Info(fmt.Sprintf("azure private secret(%s) not found on the hub.", azurePrivateSecretKey))
		azurePrivateCreds = false
	}
	// cache the Azure private secret for comparison against the hub's to detect any change
	c.azurePrivateSecret = *sAzurePrivate

	//Platform is aws if either secret exists
	awsPlatform = oidcBucket || privateLinkCreds
	c.awsPlatform = awsPlatform
	if !awsPlatform {
		c.log.Info(
			fmt.Sprintf(
				"bucket secret(%s) and private link secret(%s) not found on the hub, installing for non-AWS platform.",
				bucketSecretKey,
				privateSecretKey,
			),
		)
	}

	args := []string{
		flagNamespace, hypershiftOperatorKey.Namespace,
	}

	if oidcBucket { // if the S3 secret is found, install hypershift with s3 options
		bucketName := string(se.Data["bucket"])
		bucketRegion := string(se.Data["region"])

		if bucketName == "" {
			return fmt.Errorf("hypershift-operator-oidc-provider-s3-credentials does not contain a bucket key")
		}

		if err := c.createAwsSpokeSecret(ctx, se, true); err != nil {
			return err
		}
		c.log.Info("oidc s3 bucket, region & credential arguments included")
		awsArgs := []string{
			flagOIDCS3BucketName, bucketName,
			flagOIDCS3Region, bucketRegion,
			flagOIDCS3Secret, util.HypershiftBucketSecretName,
		}
		args = append(args, awsArgs...)

		// Set this to one to indicate that the AWS S3 bucket secret is used for the operator installation
		metrics.IsAWSS3BucketSecretConfigured.Set(1)

	}

	if privateLinkCreds { // if private link credentials is found, install hypershift with private secret options
		if err := c.createAwsSpokeSecret(ctx, spl, true); err != nil {
			return err
		}
		c.log.Info("private link region & credential arguments included")
		awsArgs := []string{
			flagAWSPrivateSecret, util.HypershiftPrivateLinkSecretName,
			"--aws-private-region", string(spl.Data["region"]),
			"--private-platform", "AWS",
		}
		args = append(args, awsArgs...)

	}

	//External DNS
	extDNSSecretKey := types.NamespacedName{Name: util.HypershiftExternalDNSSecretName, Namespace: c.clusterName}
	sExtDNS := &corev1.Secret{}
	if err := c.hubClient.Get(ctx, extDNSSecretKey, sExtDNS); err == nil {
		if awsPlatform {
			// For AWS DNS provider, users can specify either credentials or
			// aws-access-key-id and aws-secret-access-key
			if err := c.createAwsSpokeSecret(ctx, sExtDNS, false); err != nil {
				return err
			}
		} else {
			if err := c.createSpokeSecret(ctx, sExtDNS); err != nil {
				return err
			}
		}

		c.log.Info("external dns provider & domain-filter arguments included")
		awsArgs := []string{
			"--external-dns-secret", util.HypershiftExternalDNSSecretName,
			"--external-dns-domain-filter", string(sExtDNS.Data["domain-filter"]),
			"--external-dns-provider", string(sExtDNS.Data["provider"]),
		}
		args = append(args, awsArgs...)
		if txtOwnerId, exists := sExtDNS.Data["txt-owner-id"]; exists {
			args = append(args, "--external-dns-txt-owner-id", string(txtOwnerId))
		}
	} else {
		c.log.Info(fmt.Sprintf("external dns secret(%s) was not found", extDNSSecretKey))
	}

	// cache the external DNS secret for comparison againt the hub's to detect any change
	c.extDnsSecret = *sExtDNS

	// Get the hypershift operator installation flags configmap from the hub
	installFlagsCM, _ := c.getConfigMapFromHub(util.HypershiftInstallFlagsCM)
	c.installFlagsConfigmap = installFlagsCM
	installFlagsToAdd := []string{}
	if installFlagsCM.Data != nil {
		installFlagsToAdd = strings.Fields(installFlagsCM.Data["installFlagsToAdd"])
	}

	if strings.EqualFold(getParamValue(installFlagsToAdd, "--private-platform"), "Azure") {
		if getParamValue(installFlagsToAdd, "--azure-pls-resource-group") == "" {
			return fmt.Errorf(
				"azure private platform requires --azure-pls-resource-group in %s configmap",
				util.HypershiftInstallFlagsCM,
			)
		}

		if !azurePrivateCreds {
			return fmt.Errorf("azure private secret(%s) was not found on the hub", azurePrivateSecretKey)
		}

		if err := c.createSpokeSecret(ctx, sAzurePrivate); err != nil {
			return err
		}
		// The managed Azure private secret name is fixed, so inject it automatically.
		args = append(args, "--azure-private-secret", util.HypershiftAzurePrivateSecretName)
	}

	hypershiftImage := c.operatorImage
	imageStreamCMData := make(map[string]string, 0)
	if c.withOverride {
		im, err := c.readInDownstreamOverride()
		if err != nil {
			return fmt.Errorf("failed to read the downstream image override configmap, err: %w", err)
		}

		imageStreamCMData[util.HypershiftDownstreamOverride] = string(im)

		hypershiftImage = getHyperShiftOperatorImage(im)
		args = append(args, "--image-refs", filepath.Join(os.TempDir(), util.HypershiftDownstreamOverride))

		// compare installed operator images to the new image stream
		// compare locally saved secrets to the hub secrets as well
		// If they are the same, skip re-install.
		// Also force re-install if OIDC is configured on the hub but the running deployment
		// is missing the OIDC args — this can happen when MCE reconciliation overwrites the
		// HyperShift deployment without preserving the OIDC S3 configuration (ACM-35409).
		if reinstallCheckRequired &&
			!(c.operatorImagesUpdated(im, *operatorDeployment) ||
				c.secretDataUpdated(util.HypershiftBucketSecretName, *se) ||
				c.secretDataUpdated(util.HypershiftPrivateLinkSecretName, *spl) ||
				c.secretDataUpdated(util.HypershiftAzurePrivateSecretName, *sAzurePrivate) ||
				c.secretDataUpdated(util.HypershiftExternalDNSSecretName, *sExtDNS) ||
				c.configmapDataUpdated(util.HypershiftInstallFlagsCM, installFlagsCM)) &&
			(!oidcBucket || c.deploymentHasOIDCArgs(*operatorDeployment)) {
			c.log.Info("no image/secret/install-flag change, skip hypershift operator installation")

			if err := c.updateHyperShiftDeployment(ctx); err != nil {
				c.log.Error(err, "failed to update the hypershift operator deployment")
			}
			if err := c.updateExtDnsDeployment(ctx); err != nil {
				c.log.Error(err, "failed to update the external DNS operator deployment")
			}

			return nil
		}
	} else {
		args = append(args, flagHypershiftImage, hypershiftImage)
	}

	// migrate the install flags that we used to add by default
	// and add the rest of operator installation flags user specified
	args = append(args, c.buildOtherInstallFlags(installFlagsCM)...)

	// Emit metrics to indicate that hypershift operator installation is in progress
	metrics.InInstallationOrUpgradeBool.Set(1)

	job, err := c.runHyperShiftInstallJob(ctx, hypershiftImage, os.TempDir(), imageStreamCMData, args)
	if err != nil {
		// Emit metrics to indicate that hypershift operator installation is over
		metrics.InInstallationOrUpgradeBool.Set(0)
		// Emit metrics to return the number of hypershift operator installation
		// failures since the last successful installation
		metrics.InstallationOrUpgradeFailedCount.Inc()
		return err
	}

	if jobSucceeded, err := c.isInstallJobSuccessful(ctx, job.Name); !jobSucceeded || err != nil {
		if err != nil {
			// Emit metrics to indicate that hypershift operator installation is over
			metrics.InInstallationOrUpgradeBool.Set(0)
			// Emit metrics to return the number of hypershift operator installation failures
			// since the last successful installation
			metrics.InstallationOrUpgradeFailedCount.Inc()
			return err
		}

		// Emit metrics to indicate that hypershift operator installation is over
		metrics.InInstallationOrUpgradeBool.Set(0)
		// Emit metrics to return the number of hypershift operator installation
		// failures since the last successful installation
		metrics.InstallationOrUpgradeFailedCount.Inc()
		return fmt.Errorf("install HyperShift job failed")
	}
	c.log.Info(fmt.Sprintf("HyperShift install job: %s completed successfully", job.Name))

	// Emit metrics to indicate that hypershift operator installation is over
	metrics.InInstallationOrUpgradeBool.Set(0)
	// Reset the number of hypershift operator installation failures
	// since the last successful installation
	metrics.InstallationOrUpgradeFailedCount.Set(0)

	// Upon successful installation, save the secrets locally to check any changes on addon restart
	if err := c.saveSecretLocally(ctx, se); err != nil { // S3 bucket secret
		return err
	}
	if err := c.saveSecretLocally(ctx, spl); err != nil { // private link secret
		return err
	}
	if err := c.saveSecretLocally(ctx, sAzurePrivate); err != nil { // azure private secret
		return err
	}
	if err := c.saveSecretLocally(ctx, sExtDNS); err != nil { // external DNS secret
		return err
	}
	if err := c.saveConfigmapLocally(ctx, &installFlagsCM); err != nil { // hypershift operator installation flags
		return err
	}

	// Add label and update image pull secret in Hypershift deployment
	err = c.updateHyperShiftDeployment(ctx)
	if err != nil {
		c.log.Error(err, "failed to update the hypershift operator deployment")
	}

	// Add label and update image pull secret in external DNS deployment
	err = c.updateExtDnsDeployment(ctx)
	if err != nil {
		c.log.Error(err, "failed to update the external DNS operator deployment")
	}

	return nil
}

// reservedInstallFlags are flags that the controller derives from trusted
// sources (the verified image stream, the addon's own namespace, secrets it
// manages) and passes to the privileged install Job itself. The
// hypershift-operator-install-flags ConfigMap lives in a per-managed-cluster
// namespace that may be writable by a tenant namespace-admin, so it must not
// be able to override these — in particular --hypershift-image, which would
// let a tenant run an arbitrary container with the install Job's
// cluster-scoped RBAC on the hosting cluster.
var reservedInstallFlags = map[string]bool{
	flagHypershiftImage:       true,
	flagImageRefs:             true,
	flagNamespace:             true,
	flagPullSecret:            true,
	flagAdditionalTrustBundle: true,
	flagOIDCS3Secret:          true,
	flagOIDCS3Credentials:     true,
	flagOIDCS3BucketName:      true,
	flagOIDCS3Region:          true,
	flagAWSPrivateSecret:      true,
	flagAWSPrivateRegion:      true,
	flagAzurePrivateSecret:    true,
	flagExternalDNSSecret:     true,
	flagExternalDNSDomain:     true,
	flagExternalDNSProvider:   true,
	flagExternalDNSTxtOwner:   true,
}

func isReservedInstallFlag(flag string) bool {
	if i := strings.Index(flag, "="); i > 0 {
		flag = flag[:i]
	}
	return reservedInstallFlags[flag]
}

func (c *UpgradeController) buildOtherInstallFlags(installFlagsCM corev1.ConfigMap) []string {
	flagsToAdd := []string{}
	flagsToRemove := []string{}

	if installFlagsCM.Data != nil {
		c.log.Info(fmt.Sprintf("found %s configmap for the hypershift operator installation", util.HypershiftInstallFlagsCM))
		flagsToAdd = strings.Fields(installFlagsCM.Data["installFlagsToAdd"])
		flagsToRemove = strings.Fields(installFlagsCM.Data["installFlagsToRemove"])
	}

	args := []string{}

	//Enable control plane telemetry forwarding
	telemetryArgs := []string{
		"--platform-monitoring", "OperatorOnly",
	}
	// If flagsToRemove contains --platform-monitoring, do not add it.
	if !contains(flagsToRemove, "--platform-monitoring") {
		// If flagsToAdd contains --platform-monitoring, use its value.
		if contains(flagsToAdd, "--platform-monitoring") {
			val := getParamValue(flagsToAdd, "--platform-monitoring")
			if val == "" {
				c.log.Info(
					"--platform-monitoring has no value in installParamsToAdd; using default [ --platform-monitoring OperatorOnly ]",
				)
				args = append(args, telemetryArgs...)
			} else {
				c.log.Info(fmt.Sprintf("updating the install flag [ --platform-monitoring %s ]", val))
				args = append(args, []string{
					"--platform-monitoring", val,
				}...)
			}
		} else {
			args = append(args, telemetryArgs...)
		}
	}

	// Enable RHOBS
	if strings.EqualFold(os.Getenv("RHOBS_MONITORING"), "true") {
		c.log.Info("RHOBS_MONITORING=true, adding --rhobs-monitoring true --metrics-set SRE")
		rhobsArgs := []string{
			"--rhobs-monitoring",
			"true",
			"--metrics-set",
			"SRE",
		}
		args = append(args, rhobsArgs...)
	} else {
		// Self Managed specific args. These are set when RHOBS_MONITORING is not in use
		//
		// add --enable-uwm-telemetry-remote-write only if RHOBS monitoring is not enabled
		// add --enable-defaulting-webhook and --enable-validating-webhook when in self managed mode
		selfManagedArgs := []string{
			"--enable-uwm-telemetry-remote-write",
			"--enable-defaulting-webhook",
			"--enable-validating-webhook",
		}
		for _, flag := range selfManagedArgs {
			if contains(flagsToRemove, flag) {
				// skip this arg if in the flagsToRemove list.
				c.log.Info(fmt.Sprintf("installFlagsToRemove contains %s, removing it from the install flag list", flag))
			} else {
				args = append(args, flag)
			}
		}
	}

	// now add the rest of installParamsToAdd
	for _, flag := range flagsToAdd {
		// if the string is a flag key having -- prefix and not already added to the args
		if strings.HasPrefix(flag, "--") && !contains(args, flag) {
			if isReservedInstallFlag(flag) {
				c.log.Info(fmt.Sprintf(
					"install flag %s is managed by the addon controller and may not be set via the %s ConfigMap; ignoring",
					flag, util.HypershiftInstallFlagsCM))
				continue
			}
			flagVal := getParamValue(flagsToAdd, flag)
			flagArgs := []string{flag}
			if flagVal != "" {
				flagArgs = append(flagArgs, flagVal)
			}
			args = append(args, flagArgs...)
			c.log.Info(fmt.Sprintf("install flag [ %v ] added", flagArgs))
		}
	}

	return args
}

func contains(theList []string, flagToFind string) bool {
	for _, flag := range theList {
		if flag == flagToFind {
			return true
		}
	}
	return false
}

func getParamValue(s []string, e string) string {
	for i, a := range s {
		if a == e {
			if i == (len(s) - 1) {
				return ""
			}
			if !strings.HasPrefix(s[i+1], "--") {
				return s[i+1]
			} else {
				return ""
			}
		}
	}
	return ""
}

func (c *UpgradeController) createAwsSpokeSecret(
	ctx context.Context,
	hubSecret *corev1.Secret,
	regionRequired bool,
) error {
	spokeSecret := hubSecret.DeepCopy()

	region := hubSecret.Data["region"]
	awsSecretKey := hubSecret.Data["aws-secret-access-key"]
	awsKeyId := hubSecret.Data["aws-access-key-id"]
	missingCreds := hubSecret.Data["credentials"] == nil && (awsKeyId == nil || awsSecretKey == nil)
	missingRegion := region == nil && regionRequired
	if missingCreds || missingRegion {
		return fmt.Errorf("secret(%s/%s) does not contain a valid credential or region", hubSecret.Namespace, hubSecret.Name)
	} else {
		if awsSecretKey != nil {
			credentials := fmt.Sprintf(
				"[default]\naws_access_key_id = %s\naws_secret_access_key = %s",
				awsKeyId,
				awsSecretKey,
			)
			spokeSecret.Data["credentials"] = []byte(credentials)
		}
	}

	return c.createSpokeSecret(ctx, spokeSecret)
}

func (c *UpgradeController) createSpokeSecret(ctx context.Context, hubSecret *corev1.Secret) error {

	spokeSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      hubSecret.Name,
			Namespace: hypershiftOperatorKey.Namespace,
		},
	}
	c.log.Info(
		fmt.Sprintf(
			"createorupdate the the secret (%s/%s) on cluster %s",
			hypershiftOperatorKey.Namespace,
			hubSecret.Name,
			hubSecret.Namespace,
		),
	)
	_, err := controllerutil.CreateOrUpdate(ctx, c.spokeUncachedClient, spokeSecret, func() error {
		spokeSecret.Data = map[string][]byte{
			"credentials": hubSecret.Data["credentials"],
		}

		return nil
	})

	return err
}

func (c *UpgradeController) saveSecretLocally(ctx context.Context, hubSecret *corev1.Secret) error {
	if hubSecret.Name != "" {
		spokeSecret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      hubSecret.Name,
				Namespace: c.addonNamespace,
			},
		}
		c.log.Info(
			fmt.Sprintf(
				"save the secret (%s/%s) locally on cluster %s",
				c.addonNamespace,
				hubSecret.Name,
				c.clusterName,
			),
		)
		_, err := controllerutil.CreateOrUpdate(ctx, c.spokeUncachedClient, spokeSecret, func() error {
			spokeSecret.Data = hubSecret.Data
			return nil
		})
		return err
	}
	return nil
}

func (c *UpgradeController) saveConfigmapLocally(ctx context.Context, hubConfigmap *corev1.ConfigMap) error {
	if hubConfigmap.Name != "" {
		spokeConfigmap := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      hubConfigmap.Name,
				Namespace: c.addonNamespace,
			},
		}
		c.log.Info(
			fmt.Sprintf(
				"save the configmap (%s/%s) locally on cluster %s",
				c.addonNamespace,
				hubConfigmap.Name,
				c.clusterName,
			),
		)
		_, err := controllerutil.CreateOrUpdate(ctx, c.spokeUncachedClient, spokeConfigmap, func() error {
			spokeConfigmap.Data = hubConfigmap.Data
			return nil
		})
		return err
	}
	return nil
}

func (c *UpgradeController) ensurePullSecret(ctx context.Context) error {
	hoPullSecret := &corev1.Secret{}
	hoPullSecretKey := types.NamespacedName{Name: util.HypershiftOperatorPullSecret, Namespace: c.clusterName}

	hoPullSecretFound := true

	if err := c.hubClient.Get(ctx, hoPullSecretKey, hoPullSecret); err != nil {
		hoPullSecretFound = false
		if apierrors.IsNotFound(err) {
			c.log.Info("hypershift operator pull secret not found, skip copy it to the hypershift namespace",
				"namespace", c.clusterName, "name", util.HypershiftOperatorPullSecret)
		} else {
			c.log.Error(err, "failed to get hypershift operator pull secret")
		}
	}

	if !hoPullSecretFound {
		mcePullSecretKey := types.NamespacedName{Name: c.pullSecret, Namespace: c.addonNamespace}

		if err := c.spokeUncachedClient.Get(ctx, mcePullSecretKey, hoPullSecret); err != nil {
			if apierrors.IsNotFound(err) {
				c.log.Info("mce pull secret not found, skip copy it to the hypershift namespace",
					"namespace", c.addonNamespace, "name", c.pullSecret)
				return nil
			}

			return fmt.Errorf("failed to get mce pull secret, err: %w", err)
		}
	}

	hsPullSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      c.pullSecret,
			Namespace: hypershiftOperatorKey.Namespace,
		},
	}

	c.log.Info(fmt.Sprintf("createorupdate the pull secret (%s/%s)", hsPullSecret.Namespace, hsPullSecret.Name))
	_, err := controllerutil.CreateOrUpdate(ctx, c.spokeUncachedClient, hsPullSecret, func() error {
		hsPullSecret.Data = hoPullSecret.Data
		hsPullSecret.Type = hoPullSecret.Type

		return nil
	})

	return err
}

func (c *UpgradeController) isHypershiftOperatorByMCE(ctx context.Context) bool {
	obj := &appsv1.Deployment{}

	if err := c.spokeUncachedClient.Get(ctx, hypershiftOperatorKey, obj); err != nil {
		c.log.Info(
			fmt.Sprintf(
				"hypershift operator %s deployment not found after install, err: %v",
				hypershiftOperatorKey,
				err,
			),
		)
		return false
	}

	a := obj.GetAnnotations()

	return a[util.HypershiftOperatorNoMCEAnnotationKey] != "true"
}

func (c *UpgradeController) hasHostedClusters(ctx context.Context) (bool, error) {
	listopts := &client.ListOptions{}
	hcList := &hyperv1beta1.HostedClusterList{}
	if err := c.spokeUncachedClient.List(ctx, hcList, listopts); err != nil {
		return false, err
	}

	return len(hcList.Items) != 0, nil
}

func (c *UpgradeController) operatorUpgradable(ctx context.Context) (error, bool, *appsv1.Deployment) {
	obj := &appsv1.Deployment{}

	if err := c.spokeUncachedClient.Get(ctx, hypershiftOperatorKey, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, true, nil
		}

		return err, false, nil
	}

	// Check if hypershift operator deployment has "hypershift.open-cluster-management.io/not-by-mce: true" annotation
	// With this annotation, the addon agent should not install or upgrade the hypershift operator
	if obj.Annotations[util.HypershiftOperatorNoMCEAnnotationKey] == "true" {
		return nil, false, obj
	}

	return nil, true, obj
}

func (c *UpgradeController) getAgentPodPlacement() ([]corev1.Toleration, map[string]string) {
	selfPodNamespace := os.Getenv("POD_NAMESPACE")
	if len(selfPodNamespace) == 0 {
		return nil, nil
	}

	selfPodName := os.Getenv("POD_NAME")
	if len(selfPodName) == 0 {
		return nil, nil
	}

	pod := &corev1.Pod{}
	key := types.NamespacedName{Namespace: selfPodNamespace, Name: selfPodName}
	if err := c.spokeUncachedClient.Get(context.TODO(), key, pod); err != nil {
		c.log.Error(err, "failed getting addon agent pod for nodeSelector or tolerations")
		return nil, nil
	}

	return pod.Spec.Tolerations, pod.Spec.NodeSelector
}

func (c *UpgradeController) updateHyperShiftDeployment(ctx context.Context) error {
	obj := &appsv1.Deployment{}

	if err := c.spokeUncachedClient.Get(ctx, hypershiftOperatorKey, obj); err != nil {
		return err
	}

	tolerations, nodeSelector := c.getAgentPodPlacement()
	obj.Spec.Template.Spec.Tolerations = tolerations
	obj.Spec.Template.Spec.NodeSelector = nodeSelector

	// Update pull image
	if c.pullSecret != "" {
		addonPullSecretKey := types.NamespacedName{Namespace: c.addonNamespace, Name: c.pullSecret}
		addonPullSecret := &corev1.Secret{}
		if err := c.spokeUncachedClient.Get(ctx, addonPullSecretKey, addonPullSecret); err == nil {
			if obj.Spec.Template.Spec.ImagePullSecrets == nil {
				obj.Spec.Template.Spec.ImagePullSecrets = make([]corev1.LocalObjectReference, 0)
			}
			//Make sure we do not duplicate the ImagePullSecret name
			newImagePullSecrets := append(obj.Spec.Template.Spec.ImagePullSecrets,
				corev1.LocalObjectReference{Name: c.pullSecret})
			for _, secret := range obj.Spec.Template.Spec.ImagePullSecrets {
				if secret.Name == addonPullSecret.Name {
					// Secret name reference already found, revert the ImagePullSecrets
					newImagePullSecrets = obj.Spec.Template.Spec.ImagePullSecrets
					break
				}
			}
			obj.Spec.Template.Spec.ImagePullSecrets = newImagePullSecrets
		} else {
			c.log.Info("mce pull secret not found, skip update HyperShift operator to use the pull secret")
		}
	}

	if err := c.spokeUncachedClient.Update(ctx, obj); err != nil {
		return err
	}

	return nil
}

func (c *UpgradeController) updateExtDnsDeployment(ctx context.Context) error {
	obj := &appsv1.Deployment{}

	if err := c.spokeUncachedClient.Get(ctx, externalDNSOperatorKey, obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}

	tolerations, nodeSelector := c.getAgentPodPlacement()
	obj.Spec.Template.Spec.Tolerations = tolerations
	obj.Spec.Template.Spec.NodeSelector = nodeSelector

	// Update pull image
	if c.pullSecret != "" {
		addonPullSecretKey := types.NamespacedName{Namespace: c.addonNamespace, Name: c.pullSecret}
		addonPullSecret := &corev1.Secret{}
		if err := c.spokeUncachedClient.Get(ctx, addonPullSecretKey, addonPullSecret); err == nil {
			if obj.Spec.Template.Spec.ImagePullSecrets == nil {
				obj.Spec.Template.Spec.ImagePullSecrets = make([]corev1.LocalObjectReference, 0)
			}
			//Make sure we do not duplicate the ImagePullSecret name
			newImagePullSecrets := append(obj.Spec.Template.Spec.ImagePullSecrets,
				corev1.LocalObjectReference{Name: c.pullSecret})
			for _, secret := range obj.Spec.Template.Spec.ImagePullSecrets {
				if secret.Name == addonPullSecret.Name {
					// Secret name reference already found, revert the ImagePullSecrets
					newImagePullSecrets = obj.Spec.Template.Spec.ImagePullSecrets
					break
				}
			}
			obj.Spec.Template.Spec.ImagePullSecrets = newImagePullSecrets
		} else {
			c.log.Info("mce pull secret not found, skip update HyperShift operator to use the pull secret")
		}
	}

	if err := c.spokeUncachedClient.Update(ctx, obj); err != nil {
		return err
	}

	return nil
}

func (c *UpgradeController) readInDownstreamOverride() ([]byte, error) {
	// This is the original image stream configmap from the MCE installer
	cm := &corev1.ConfigMap{}
	cmKey := types.NamespacedName{Name: util.HypershiftDownstreamOverride, Namespace: c.addonNamespace}

	if err := c.spokeUncachedClient.Get(context.TODO(), cmKey, cm); err != nil {
		return nil, fmt.Errorf("failed to get the downstream image override configmap, err: %w", err)
	}

	d := cm.Data[util.HypershiftOverrideKey]

	im, err := base64.StdEncoding.DecodeString(d)
	if err != nil {
		return nil, err
	}

	// This is the user provided upgrade images configmap
	// Override the image values in the installer provided imagestream with this
	imUpgradeConfigMap, _ := c.getConfigMapFromHub(util.HypershiftOverrideImagesCM)
	if imUpgradeConfigMap.Data != nil {
		c.log.Info(
			fmt.Sprintf(
				"found %s configmap, overriding hypershift images in the imagestream",
				util.HypershiftOverrideImagesCM,
			),
		)

		im, err = c.getUpdatedImageStream(im, imUpgradeConfigMap.Data)
		if err != nil {
			return nil, err
		}
	}

	// cache the configmap for comparison againt the hub's to detect any change
	c.imageOverrideConfigmap = imUpgradeConfigMap

	return im, nil
}

func (c *UpgradeController) getUpdatedImageStream(im []byte, upgradeImagesMap map[string]string) ([]byte, error) {
	imObj := &imageapi.ImageStream{}
	if err := yaml.Unmarshal(im, imObj); err != nil {
		return nil, err
	}

	for k, v := range upgradeImagesMap {
		c.log.Info(fmt.Sprintf("upgrade image %s:%s", k, v))
		overrideImageInImageStream(imObj, k, v)
	}

	im, err := yaml.Marshal(imObj)
	if err != nil {
		return nil, err
	}

	return im, nil
}

func overrideImageInImageStream(imObj *imageapi.ImageStream, overrideImageName, overrideImageValue string) {
	for _, tag := range imObj.Spec.Tags {
		if tag.Name == overrideImageName {
			tag.From.Name = overrideImageValue
			break
		}
	}
}

func getHyperShiftOperatorImage(im []byte) string {
	imObj := &imageapi.ImageStream{}
	if err := yaml.Unmarshal(im, imObj); err != nil {
		return ""
	}

	for _, tag := range imObj.Spec.Tags {
		if tag.Name == util.ImageStreamHypershiftOperator {
			return tag.From.Name
		}
	}
	return ""
}

func (c *UpgradeController) operatorImagesUpdated(im []byte, operatorDeployment appsv1.Deployment) bool {
	different := false

	hsOperatorContainer := operatorDeployment.Spec.Template.Spec.Containers[0]

	imObj := &imageapi.ImageStream{}
	if err := yaml.Unmarshal(im, imObj); err != nil {
		c.log.Error(err, "failed to get image stream content")
		return false
	}

	c.log.Info("comparing hypershift operator images to the existing hypershift operator")
	for _, tag := range imObj.Spec.Tags {
		switch tag.Name {
		case util.ImageStreamAgentCapiProvider:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageAgentCapiProvider) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamAgentCapiProvider))
				different = true
			}
		case util.ImageStreamAwsCapiProvider:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageAwsCapiProvider) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamAwsCapiProvider))
				different = true
			}
		case util.ImageStreamAwsEncyptionProvider:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageAwsEncyptionProvider) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamAwsEncyptionProvider))
				different = true
			}
		case util.ImageStreamAzureCapiProvider:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageAzureCapiProvider) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamAzureCapiProvider))
				different = true
			}
		case util.ImageStreamClusterApi:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageClusterApi) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamClusterApi))
				different = true
			}
		case util.ImageStreamKonnectivity:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageKonnectivity) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamKonnectivity))
				different = true
			}
		case util.ImageStreamKubevertCapiProvider:
			if tag.From.Name != getContainerEnvVar(hsOperatorContainer.Env, util.HypershiftEnvVarImageKubevertCapiProvider) {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamKubevertCapiProvider))
				different = true
			}
		case util.ImageStreamHypershiftOperator:
			if tag.From.Name != hsOperatorContainer.Image {
				c.log.Info(fmt.Sprintf("image(%s) has changed", util.ImageStreamHypershiftOperator))
				different = true
			}
		}
	}

	return different
}

func getContainerEnvVar(envVars []corev1.EnvVar, imageName string) string {
	for _, ev := range envVars {
		if ev.Name == imageName {
			return ev.Value
		}
	}
	return ""
}

// deploymentHasOIDCArgs returns true if the HyperShift operator deployment already
// contains all three required OIDC S3 storage provider arguments (bucket-name, region,
// and credentials/secret). Checking all three guards against partial stripping where
// only some flags are removed while the bucket-name remains, which would still result
// in an incomplete OIDC configuration. Each flag is matched exactly (--flag value form)
// or as a prefix of "--flag=" (--flag=value form) to avoid false-positive matches on
// flags that share a common prefix (e.g. --oidc-storage-provider-s3-regionX).
// Used to detect when MCE reconciliation has overwritten the deployment without OIDC
// args so the addon agent forces a reinstall to restore them (ACM-35409).
func (c *UpgradeController) deploymentHasOIDCArgs(operatorDeployment appsv1.Deployment) bool {
	if len(operatorDeployment.Spec.Template.Spec.Containers) == 0 {
		return false
	}
	hasBucket := false
	hasRegion := false
	hasSecret := false
	for _, arg := range operatorDeployment.Spec.Template.Spec.Containers[0].Args {
		switch {
		case oidcFlagMatch(arg, flagOIDCS3BucketName):
			hasBucket = true
		case oidcFlagMatch(arg, flagOIDCS3Region):
			hasRegion = true
		// hypershift install may render the secret arg as either
		// --oidc-storage-provider-s3-secret (secret name) or
		// --oidc-storage-provider-s3-credentials (file path).
		case oidcFlagMatch(arg, flagOIDCS3Secret),
			oidcFlagMatch(arg, flagOIDCS3Credentials):
			hasSecret = true
		}
	}
	return hasBucket && hasRegion && hasSecret
}

// oidcFlagMatch returns true when arg matches flag exactly (space-separated form:
// --flag value) or as a "--flag=..." prefix (equals form: --flag=value).
func oidcFlagMatch(arg, flag string) bool {
	return arg == flag || strings.HasPrefix(arg, flag+"=")
}

func (c *UpgradeController) secretDataUpdated(secretName string, secret corev1.Secret) bool {
	c.log.Info(
		fmt.Sprintf(
			"comparing hypershift operator installation secret(%s) to the locally saved secret",
			secretName,
		),
	)
	secretKey := types.NamespacedName{Name: secretName, Namespace: c.addonNamespace}
	localSecret := &corev1.Secret{}
	if err := c.spokeUncachedClient.Get(context.TODO(), secretKey, localSecret); err != nil && !apierrors.IsNotFound(err) {
		c.log.Error(err, "failed to find secret:") // just log and continue
	}

	if !reflect.DeepEqual(localSecret.Data, secret.Data) { // compare only the secret data
		c.log.Info("the secret has changed")
		return true
	}

	return false
}

func (c *UpgradeController) configmapDataUpdated(cmName string, cm corev1.ConfigMap) bool {
	c.log.Info(
		fmt.Sprintf(
			"comparing hypershift operator installation flags configmap(%s) to the locally saved configmap",
			cmName,
		),
	)
	cmKey := types.NamespacedName{Name: cmName, Namespace: c.addonNamespace}
	localCM := &corev1.ConfigMap{}
	if err := c.spokeUncachedClient.Get(context.TODO(), cmKey, localCM); err != nil && !apierrors.IsNotFound(err) {
		c.log.Error(err, "failed to find configmap:") // just log and continue
	}

	if !reflect.DeepEqual(localCM.Data, cm.Data) { // compare only the configmap data
		c.log.Info("the configmap has changed")
		return true
	}

	return false
}
