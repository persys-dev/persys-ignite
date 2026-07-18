// Package config defines the declarative Cluster specification consumed by
// Persys Ignite. Types in this file mirror the YAML schema described in the
// Ignite design document (apiVersion: ignite.persys.dev/v1, kind: Cluster).
package config

// DefaultRepoURL is used when neither `ignite init --repo-url` nor
// ignite.yaml's repoURL is set. It points at the public upstream project,
// which is enough to try Ignite out immediately -- but since you won't
// have push access to it, a real deployment should fork it and override
// this with your own remote.
const DefaultRepoURL = "https://github.com/persys-dev/persys-cloud"

// Cluster is the top level declarative object stored in Git. It is the single
// source of truth for the "Desired State" half of the reconciliation loop.
type Cluster struct {
	APIVersion string      `yaml:"apiVersion" json:"apiVersion"`
	Kind       string      `yaml:"kind" json:"kind"`
	Metadata   Metadata    `yaml:"metadata" json:"metadata"`
	Spec       ClusterSpec `yaml:"spec" json:"spec"`

	// SourcePath and SourceCommit are populated by the loader, not read from
	// YAML. They let the reconciler stamp state history with provenance.
	SourcePath   string `yaml:"-" json:"-"`
	SourceCommit string `yaml:"-" json:"-"`
}

type Metadata struct {
	Name string `yaml:"name" json:"name"`
}

// Mode selects how the control plane and compute agents are deployed.
type Mode string

const (
	ModeAIO         Mode = "aio"
	ModeHA          Mode = "ha"
	ModeDistributed Mode = "distributed"
)

// HostMode selects the runtime Ignite uses to materialize services on a
// given host.
type HostMode string

const (
	HostModeAuto      HostMode = "auto"
	HostModeSystemd   HostMode = "systemd"
	HostModeContainer HostMode = "container"
	HostModeVM        HostMode = "vm"
)

type ClusterSpec struct {
	Mode         Mode             `yaml:"mode" json:"mode"`
	Host         HostSpec         `yaml:"host" json:"host"`
	ControlPlane ControlPlaneSpec `yaml:"controlPlane" json:"controlPlane"`
	ComputePools []ComputePool    `yaml:"computePools" json:"computePools"`
	Providers    ProvidersSpec    `yaml:"providers" json:"providers"`
	GitOps       GitOpsSpec       `yaml:"gitops" json:"gitops"`
	Recovery     RecoverySpec     `yaml:"recovery" json:"recovery"`
}

type HostSpec struct {
	Mode      HostMode      `yaml:"mode" json:"mode"`
	Resources HostResources `yaml:"resources" json:"resources"`
}

type HostResources struct {
	ControlPlane ResourceSpec `yaml:"controlPlane" json:"controlPlane"`
}

type ResourceSpec struct {
	CPU    int    `yaml:"cpu" json:"cpu"`
	Memory string `yaml:"memory" json:"memory"`
}

type ControlPlaneSpec struct {
	Replicas     int    `yaml:"replicas" json:"replicas"`
	Version      string `yaml:"version" json:"version"`
	StorageClass string `yaml:"storageClass" json:"storageClass"`
}

// ComputePool describes a homogeneous group of compute nodes running
// compute-agent. Because Persys Anvil (bare-metal auto-provisioning) is not
// yet available, a pool may optionally declare a static `nodes` list of
// pre-existing hosts. When present, the Ansible provider uses that list
// instead of asking Anvil to discover hardware.
type ComputePool struct {
	Name          string       `yaml:"name" json:"name"`
	Replicas      int          `yaml:"replicas" json:"replicas"`
	HardwareClass string       `yaml:"hardwareClass" json:"hardwareClass"`
	Agent         AgentSpec    `yaml:"agent" json:"agent"`
	Nodes         []StaticNode `yaml:"nodes,omitempty" json:"nodes,omitempty"`
}

// StaticNode is a manually enrolled (or Ansible-provisioned) compute host.
// This is the interim substitute for Anvil's hardware discovery.
type StaticNode struct {
	Name string `yaml:"name" json:"name"`
	Host string `yaml:"host" json:"host"` // IP or DNS name, used for SSH
	User string `yaml:"user,omitempty" json:"user,omitempty"`
	Port int    `yaml:"port,omitempty" json:"port,omitempty"`
	// SSHKeyPath overrides the ansible provider's default private key.
	SSHKeyPath string            `yaml:"sshKeyPath,omitempty" json:"sshKeyPath,omitempty"`
	Labels     map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

type AgentSpec struct {
	Image   string         `yaml:"image" json:"image"`
	Version string         `yaml:"version" json:"version"`
	Config  map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
}

// ProvidersSpec selects the Provider Engine backends used for virtualization
// and bare-metal. baremetal accepts "anvil", "anvil-mock", or "ansible".
type ProvidersSpec struct {
	Virtualization string `yaml:"virtualization" json:"virtualization"`
	Baremetal      string `yaml:"baremetal" json:"baremetal"`
}

type GitOpsSpec struct {
	ReconcileInterval string      `yaml:"reconcileInterval" json:"reconcileInterval"`
	AutoUpgrade       bool        `yaml:"autoUpgrade" json:"autoUpgrade"`
	UpstreamRepo      string      `yaml:"upstreamRepo" json:"upstreamRepo"`
	Webhook           WebhookSpec `yaml:"webhook" json:"webhook"`
}

type WebhookSpec struct {
	Enabled   bool   `yaml:"enabled" json:"enabled"`
	Port      int    `yaml:"port" json:"port"`
	SecretRef string `yaml:"secretRef" json:"secretRef"`
}

type RecoverySpec struct {
	Enabled        bool   `yaml:"enabled" json:"enabled"`
	BackupInterval string `yaml:"backupInterval" json:"backupInterval"`
	BackupDir      string `yaml:"backupDir,omitempty" json:"backupDir,omitempty"`
}

// IgniteConfig holds global, host-local settings that are NOT part of the
// GitOps-managed Cluster spec (e.g. where to find the git repo locally,
// which secret backend to use). This lives in a local ignite.yaml, not Git.
type IgniteConfig struct {
	WorkDir string `yaml:"workDir" json:"workDir"`
	// RepoDir is the actual persys-cloud checkout Ignite reads cluster.yaml
	// and infra/docker/docker-compose.yml from. This is normally the exact
	// directory `ignite init` already cloned (or was pointed at) -- set
	// explicitly here so `ignite bootstrap`/`serve` reuse that same
	// checkout instead of cloning a second copy under WorkDir. If left
	// empty, defaults to "<WorkDir>/repo" for backward compatibility with
	// hand-written ignite.yaml files that predate this field.
	RepoDir       string            `yaml:"repoDir,omitempty" json:"repoDir,omitempty"`
	RepoURL       string            `yaml:"repoURL" json:"repoURL"`
	Branch        string            `yaml:"branch" json:"branch"`
	ClusterFile   string            `yaml:"clusterFile" json:"clusterFile"`
	APIAddr       string            `yaml:"apiAddr" json:"apiAddr"`
	SecretBackend SecretBackendSpec `yaml:"secretBackend" json:"secretBackend"`
	VM            VMSpec            `yaml:"vm,omitempty" json:"vm,omitempty"`
}

// VMSpec configures the "vm" Host Adapter: where to find a base cloud
// image and how to reach the VM over SSH once it's up. Only consulted
// when spec.host.mode: vm is selected in cluster.yaml.
type VMSpec struct {
	URI           string `yaml:"uri,omitempty" json:"uri,omitempty"`                     // libvirt connection URI, default qemu:///system
	Name          string `yaml:"name,omitempty" json:"name,omitempty"`                   // domain name, default "persys-control-plane"
	ImagePath     string `yaml:"imagePath,omitempty" json:"imagePath,omitempty"`         // path to a cloud .qcow2 image
	SSHUser       string `yaml:"sshUser,omitempty" json:"sshUser,omitempty"`             // default "ubuntu"
	SSHPubKeyPath string `yaml:"sshPubKeyPath,omitempty" json:"sshPubKeyPath,omitempty"` // injected via cloud-init
	SSHKeyPath    string `yaml:"sshKeyPath,omitempty" json:"sshKeyPath,omitempty"`       // private key, for the Ansible run
}

type SecretBackendSpec struct {
	Type      string `yaml:"type" json:"type"` // "local" or "vault"
	VaultAddr string `yaml:"vaultAddr,omitempty" json:"vaultAddr,omitempty"`
}

// HardwareClass describes a class of compute hardware. Consumed by Anvil
// (or, in its absence, informational metadata attached to static nodes).
type HardwareClass struct {
	Name   string            `yaml:"name" json:"name"`
	CPU    int               `yaml:"cpu" json:"cpu"`
	Memory string            `yaml:"memory" json:"memory"`
	GPU    string            `yaml:"gpu,omitempty" json:"gpu,omitempty"`
	Labels map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}
