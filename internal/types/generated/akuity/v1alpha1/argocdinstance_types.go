// This is an auto-generated file. DO NOT EDIT
/*
Copyright 2023 Akuity, Inc.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status

// ArgoCD is the Schema for the argocd API
type ArgoCD struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ArgoCDSpec `json:"spec,omitempty"`
}

//+kubebuilder:object:root=true

// ArgoCDList contains a list of ArgoCD
type ArgoCDList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ArgoCD `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ArgoCD{}, &ArgoCDList{})
}

// MCPServerConfig turns MCP agent access on or off for the instance. Declared here because
// the generator only copies structs from the instance's own proto package; the API type lives
// in types/mcp/v1.
type MCPServerConfig struct {
	// No omitempty: an exported manifest must carry enabled: false for apply (a merge patch) to turn MCP off.
	Enabled *bool `json:"enabled"`
}

type ArgoCDSpec struct {
	Description string `json:"description"`
	Version     string `json:"version"`
	// Shard carries omitempty to match KargoSpec.Shard. It changes no behaviour
	// today: the only place this struct is marshalled is the export handler, which
	// always fills Shard via instances.DisplayShard and so never emits an empty
	// value (a default-shard instance exports as the default shard's display name,
	// e.g. "us0"). The tag guards a future construction site that leaves Shard
	// unset, so it renders as an absent key rather than "shard": "".
	Shard        string       `json:"shard,omitempty"`
	InstanceSpec InstanceSpec `json:"instanceSpec,omitempty"`
}

type ArgoCDExtensionInstallEntry struct {
	Id      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
}

type ClusterCustomization struct {
	AutoUpgradeDisabled   *bool                `json:"autoUpgradeDisabled,omitempty"`
	Kustomization         runtime.RawExtension `json:"kustomization,omitempty"`
	AppReplication        *bool                `json:"appReplication,omitempty"`
	RedisTunneling        *bool                `json:"redisTunneling,omitempty"`
	ServerSideDiffEnabled *bool                `json:"serverSideDiffEnabled,omitempty"`
	Connectivity          Connectivity         `json:"connectivity,omitempty"`
	CustomCaBundle        string               `json:"customCaBundle,omitempty"`
	Size                  ClusterSize          `json:"size,omitempty"`
	AutoscalerConfig      *AutoScalerConfig    `json:"autoscalerConfig,omitempty"`
}

type AppsetPolicy struct {
	Policy         string `json:"policy,omitempty"`
	OverridePolicy *bool  `json:"overridePolicy,omitempty"`
}

type AgentPermissionsRule struct {
	ApiGroups []string `json:"apiGroups,omitempty"`
	Resources []string `json:"resources,omitempty"`
	Verbs     []string `json:"verbs,omitempty"`
}

type CrossplaneExtensionResource struct {
	Group string `json:"group,omitempty"`
}

type CrossplaneExtension struct {
	Resources []*CrossplaneExtensionResource `json:"resources,omitempty"`
}

type AkuityIntelligenceExtension struct {
	Enabled                  *bool    `json:"enabled,omitempty"`
	AllowedUsernames         []string `json:"allowedUsernames,omitempty"`
	AllowedGroups            []string `json:"allowedGroups,omitempty"`
	AiSupportEngineerEnabled *bool    `json:"aiSupportEngineerEnabled,omitempty"`
	ModelVersion             string   `json:"modelVersion,omitempty"`
}

type ClusterAddonsExtension struct {
	Enabled          *bool    `json:"enabled,omitempty"`
	AllowedUsernames []string `json:"allowedUsernames,omitempty"`
	AllowedGroups    []string `json:"allowedGroups,omitempty"`
}

type TargetSelector struct {
	ArgocdApplications []string `json:"argocdApplications,omitempty"`
	K8SNamespaces      []string `json:"k8sNamespaces,omitempty"`
	Clusters           []string `json:"clusters,omitempty"`
	DegradedFor        *string  `json:"degradedFor,omitempty"`
}

type Runbook struct {
	Name              string          `json:"name,omitempty"`
	Content           string          `json:"content,omitempty"`
	AppliedTo         *TargetSelector `json:"appliedTo,omitempty"`
	SlackChannelNames []string        `json:"slackChannelNames,omitempty"`
}

type IncidentWebhookConfig struct {
	Name                           string `json:"name,omitempty"`
	DescriptionPath                string `json:"descriptionPath,omitempty"`
	ClusterPath                    string `json:"clusterPath,omitempty"`
	K8SNamespacePath               string `json:"k8sNamespacePath,omitempty"`
	ArgocdApplicationNamePath      string `json:"argocdApplicationNamePath,omitempty"`
	ArgocdApplicationNamespacePath string `json:"argocdApplicationNamespacePath,omitempty"`
	TitlePath                      string `json:"titlePath,omitempty"`
}

type IncidentsGroupingConfig struct {
	K8SNamespaces          []string `json:"k8sNamespaces,omitempty"`
	ArgocdApplicationNames []string `json:"argocdApplicationNames,omitempty"`
}

type IncidentInvestigationApprovalScope struct {
	ArgocdApplications      []string `json:"argocdApplications,omitempty"`
	K8SNamespaces           []string `json:"k8sNamespaces,omitempty"`
	Clusters                []string `json:"clusters,omitempty"`
	ConsecutiveAutoClosures int32    `json:"consecutiveAutoClosures,omitempty"`
}

type IncidentInvestigationApprovalConfig struct {
	Scopes []*IncidentInvestigationApprovalScope `json:"scopes,omitempty"`
}

type IncidentsConfig struct {
	Triggers              []*TargetSelector                    `json:"triggers,omitempty"`
	Webhooks              []*IncidentWebhookConfig             `json:"webhooks,omitempty"`
	Grouping              *IncidentsGroupingConfig             `json:"grouping,omitempty"`
	InvestigationApproval *IncidentInvestigationApprovalConfig `json:"investigationApproval,omitempty"`
}

type RunbookRepo struct {
	RepoUrl    string                     `json:"repoUrl,omitempty"`
	Revision   *string                    `json:"revision,omitempty"`
	Path       *string                    `json:"path,omitempty"`
	AppliedFor map[string]*TargetSelector `json:"appliedFor,omitempty"`
}

type AIConfig struct {
	Runbooks                          []*Runbook       `json:"runbooks,omitempty"`
	Incidents                         *IncidentsConfig `json:"incidents,omitempty"`
	ArgocdSlackService                *string          `json:"argocdSlackService,omitempty"`
	ArgocdSlackChannels               []string         `json:"argocdSlackChannels,omitempty"`
	RunbookRepos                      []*RunbookRepo   `json:"runbookRepos,omitempty"`
	InheritArgocdSubscriptionTriggers []string         `json:"inheritArgocdSubscriptionTriggers,omitempty"`
}

type AdditionalAttributeRule struct {
	Group       string   `json:"group,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	Annotations []string `json:"annotations,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Namespace   string   `json:"namespace,omitempty"`
}

type KubeVisionConfig struct {
	CveScanConfig        *CveScanConfig             `json:"cveScanConfig,omitempty"`
	AiConfig             *AIConfig                  `json:"aiConfig,omitempty"`
	AdditionalAttributes []*AdditionalAttributeRule `json:"additionalAttributes,omitempty"`
}

type AppInAnyNamespaceConfig struct {
	Enabled *bool `json:"enabled,omitempty"`
}

type CustomDeprecatedAPI struct {
	ApiVersion                     string `json:"apiVersion,omitempty"`
	NewApiVersion                  string `json:"newApiVersion,omitempty"`
	DeprecatedInKubernetesVersion  string `json:"deprecatedInKubernetesVersion,omitempty"`
	UnavailableInKubernetesVersion string `json:"unavailableInKubernetesVersion,omitempty"`
}

type CveScanConfig struct {
	ScanEnabled    *bool  `json:"scanEnabled,omitempty"`
	RescanInterval string `json:"rescanInterval,omitempty"`
}

type ObjectSelector struct {
	MatchLabels      map[string]string           `json:"matchLabels,omitempty"`
	MatchExpressions []*LabelSelectorRequirement `json:"matchExpressions,omitempty"`
}

type LabelSelectorRequirement struct {
	Key      *string  `json:"key,omitempty"`
	Operator *string  `json:"operator,omitempty"`
	Values   []string `json:"values,omitempty"`
}

type ClusterSecretMapping struct {
	Clusters *ObjectSelector `json:"clusters,omitempty"`
	Secrets  *ObjectSelector `json:"secrets,omitempty"`
}

type SecretsManagementConfig struct {
	Sources      []*ClusterSecretMapping `json:"sources,omitempty"`
	Destinations []*ClusterSecretMapping `json:"destinations,omitempty"`
}

type ApplicationSetExtension struct {
	Enabled *bool `json:"enabled,omitempty"`
}

type BucketRateLimiting struct {
	Enabled    *bool  `json:"enabled,omitempty"`
	BucketSize uint32 `json:"bucketSize,omitempty"`
	BucketQps  uint32 `json:"bucketQps,omitempty"`
}

type ItemRateLimiting struct {
	Enabled         *bool   `json:"enabled,omitempty"`
	FailureCooldown uint32  `json:"failureCooldown,omitempty"`
	BaseDelay       uint32  `json:"baseDelay,omitempty"`
	MaxDelay        uint32  `json:"maxDelay,omitempty"`
	BackoffFactor   float32 `json:"backoffFactor,omitempty"`
}

type AppReconciliationsRateLimiting struct {
	BucketRateLimiting *BucketRateLimiting `json:"bucketRateLimiting,omitempty"`
	ItemRateLimiting   *ItemRateLimiting   `json:"itemRateLimiting,omitempty"`
}

type ConfigManagementToolVersions struct {
	DefaultVersion     string   `json:"defaultVersion,omitempty"`
	AdditionalVersions []string `json:"additionalVersions,omitempty"`
}

type ManifestGeneration struct {
	Kustomize *ConfigManagementToolVersions `json:"kustomize,omitempty"`
}

type InstanceSpec struct {
	IpAllowList                     []*IPAllowListEntry             `json:"ipAllowList,omitempty"`
	Subdomain                       string                          `json:"subdomain,omitempty"`
	DeclarativeManagementEnabled    *bool                           `json:"declarativeManagementEnabled,omitempty"`
	Extensions                      []*ArgoCDExtensionInstallEntry  `json:"extensions,omitempty"`
	ClusterCustomizationDefaults    *ClusterCustomization           `json:"clusterCustomizationDefaults,omitempty"`
	ImageUpdaterEnabled             *bool                           `json:"imageUpdaterEnabled,omitempty"`
	BackendIpAllowListEnabled       *bool                           `json:"backendIpAllowListEnabled,omitempty"`
	RepoServerDelegate              *RepoServerDelegate             `json:"repoServerDelegate,omitempty"`
	AuditExtensionEnabled           *bool                           `json:"auditExtensionEnabled,omitempty"`
	SyncHistoryExtensionEnabled     *bool                           `json:"syncHistoryExtensionEnabled,omitempty"`
	CrossplaneExtension             *CrossplaneExtension            `json:"crossplaneExtension,omitempty"`
	ImageUpdaterDelegate            *ImageUpdaterDelegate           `json:"imageUpdaterDelegate,omitempty"`
	AppSetDelegate                  *AppSetDelegate                 `json:"appSetDelegate,omitempty"`
	AppsetPolicy                    *AppsetPolicy                   `json:"appsetPolicy,omitempty"`
	HostAliases                     []*HostAliases                  `json:"hostAliases,omitempty"`
	AgentPermissionsRules           []*AgentPermissionsRule         `json:"agentPermissionsRules,omitempty"`
	Fqdn                            string                          `json:"fqdn,omitempty"`
	MultiClusterK8SDashboardEnabled *bool                           `json:"multiClusterK8sDashboardEnabled,omitempty"`
	AkuityIntelligenceExtension     *AkuityIntelligenceExtension    `json:"akuityIntelligenceExtension,omitempty"`
	ImageUpdaterVersion             string                          `json:"imageUpdaterVersion,omitempty"`
	CustomDeprecatedApis            []*CustomDeprecatedAPI          `json:"customDeprecatedApis,omitempty"`
	KubeVisionConfig                *KubeVisionConfig               `json:"kubeVisionConfig,omitempty"`
	AppInAnyNamespaceConfig         *AppInAnyNamespaceConfig        `json:"appInAnyNamespaceConfig,omitempty"`
	Basepath                        string                          `json:"basepath,omitempty"`
	AppsetProgressiveSyncsEnabled   *bool                           `json:"appsetProgressiveSyncsEnabled,omitempty"`
	Secrets                         *SecretsManagementConfig        `json:"secrets,omitempty"`
	AppsetPlugins                   []*AppsetPlugins                `json:"appsetPlugins,omitempty"`
	ApplicationSetExtension         *ApplicationSetExtension        `json:"applicationSetExtension,omitempty"`
	AppReconciliationsRateLimiting  *AppReconciliationsRateLimiting `json:"appReconciliationsRateLimiting,omitempty"`
	MetricsIngressUsername          *string                         `json:"metricsIngressUsername,omitempty"`
	MetricsIngressPasswordHash      *string                         `json:"metricsIngressPasswordHash,omitempty"`
	PrivilegedNotificationCluster   *string                         `json:"privilegedNotificationCluster,omitempty"`
	ClusterAddonsExtension          *ClusterAddonsExtension         `json:"clusterAddonsExtension,omitempty"`
	ManifestGeneration              *ManifestGeneration             `json:"manifestGeneration,omitempty"`
	PreferControlPlaneRepoServer    *bool                           `json:"preferControlPlaneRepoServer,omitempty"`
	TerminationProtectionEnabled    *bool                           `json:"terminationProtectionEnabled,omitempty"`
	TerminationProtectionNotes      *string                         `json:"terminationProtectionNotes,omitempty"`
	Connectivity                    Connectivity                    `json:"connectivity,omitempty"`
	McpServer                       *MCPServerConfig                `json:"mcpServer,omitempty"`
	AppsetNewGitFileGlobbingEnabled *bool                           `json:"appsetNewGitFileGlobbingEnabled,omitempty"`
	PinnedAgentVersion              *string                         `json:"pinnedAgentVersion,omitempty"`
	AppsetScmConfig                 *AppsetScmConfig                `json:"appsetScmConfig,omitempty"`
	AppsetInAnyNamespaceEnabled     *bool                           `json:"appsetInAnyNamespaceEnabled,omitempty"`
}

type AppsetScmConfig struct {
	ScmProvidersDisabled       *bool    `json:"scmProvidersDisabled,omitempty"`
	AllowedScmProviders        []string `json:"allowedScmProviders,omitempty"`
	TokenRefStrictModeDisabled *bool    `json:"tokenRefStrictModeDisabled,omitempty"`
}

type AppsetPlugins struct {
	Name           string `json:"name,omitempty"`
	Token          string `json:"token,omitempty"`
	BaseUrl        string `json:"baseUrl,omitempty"`
	RequestTimeout int32  `json:"requestTimeout,omitempty"`
}

type ManagedCluster struct {
	ClusterName string `json:"clusterName,omitempty"`
}

type RepoServerDelegate struct {
	ControlPlane   *bool           `json:"controlPlane,omitempty"`
	ManagedCluster *ManagedCluster `json:"managedCluster,omitempty"`
}

type ImageUpdaterDelegate struct {
	ControlPlane   *bool           `json:"controlPlane,omitempty"`
	ManagedCluster *ManagedCluster `json:"managedCluster,omitempty"`
}

type AppSetDelegate struct {
	ManagedCluster *ManagedCluster `json:"managedCluster,omitempty"`
}

type IPAllowListEntry struct {
	Ip          string `json:"ip,omitempty"`
	Description string `json:"description,omitempty"`
}

type HostAliases struct {
	Ip        string   `json:"ip,omitempty"`
	Hostnames []string `json:"hostnames,omitempty"`
}
