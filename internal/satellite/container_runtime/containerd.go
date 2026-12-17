package runtime

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	containerdCertsDir   = "/etc/containerd/certs.d"
	containerdConfigPath = "/etc/containerd/config.toml"
)

// setContainerdConfig writes hosts.toml for multiple upstream registries and updates containerd registry plugin
func setContainerdConfig(upstreamRegistries []string, proxyEndpoint string) (string, error) {
	backupPath, err := configureContainerd(containerdCertsDir)
	if err != nil {
		return backupPath, fmt.Errorf("failed to configure registry plugin: %w", err)
	}

	for _, registryURL := range upstreamRegistries {
		if err := writeContainerdHostToml(registryURL, proxyEndpoint); err != nil {
			return backupPath, fmt.Errorf("failed to configure containerd for %s: %w", registryURL, err)
		}
	}

	return backupPath, nil
}

// writeContainerdHostToml creates or updates hosts.toml for a registry.
// The file is edited as a generic TOML table, same as configureContainerd.
// A typed host struct only keeps capabilities, so skip_verify, certificates,
// headers, and any other host field would be dropped on the way back out.
func writeContainerdHostToml(registryURL, proxyEndpoint string) error {
	return writeContainerdHostInDir(containerdCertsDir, registryURL, proxyEndpoint)
}

func writeContainerdHostInDir(certsDir, registryURL, proxyEndpoint string) error {
	dir := filepath.Join(certsDir, registryURL)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}

	return writeContainerdHostsFile(filepath.Join(dir, "hosts.toml"), registryURL, proxyEndpoint)
}

// writeContainerdHostsFile backs up path, adds the satellite endpoint, and
// writes the document back. An existing server value is left unchanged.
func writeContainerdHostsFile(path, registryURL, proxyEndpoint string) error {
	// Leave the timestamped backup in place. It holds the pre-change bytes,
	// including comments this rewrite does not keep.
	if _, err := backupFile(path); err != nil {
		return fmt.Errorf("failed to backup %s: %w", path, err)
	}

	cfg, err := loadToml(path)
	if err != nil {
		return err
	}
	if err := mergeContainerdMirror(cfg, registryURL, proxyEndpoint); err != nil {
		return fmt.Errorf("failed to update %s: %w", path, err)
	}

	encoded, err := encodeTOML(cfg)
	if err != nil {
		return fmt.Errorf("failed to encode hosts.toml: %w", err)
	}
	if err := replaceFile(path, encoded); err != nil {
		return fmt.Errorf("failed to write hosts.toml: %w", err)
	}

	return nil
}

// mergeContainerdMirror adds the satellite as a pull/resolve host.
// Other hosts and their fields are not modified.
func mergeContainerdMirror(cfg map[string]any, registryURL, proxyEndpoint string) error {
	hosts, err := containerdHostTable(cfg)
	if err != nil {
		return err
	}
	if err := setContainerdMirrorHost(hosts, ensureScheme(proxyEndpoint, "http")); err != nil {
		return err
	}
	ensureContainerdServer(cfg, registryURL)

	return nil
}

// ensureContainerdServer fills server only when the document does not already
// have one. The server is the upstream containerd uses after the mirrors, and
// for docker.io that is often https://registry-1.docker.io rather than
// https://docker.io.
func ensureContainerdServer(cfg map[string]any, registryURL string) {
	raw, exists := cfg["server"]
	if exists {
		server, isString := raw.(string)
		if !isString || strings.TrimSpace(server) != "" {
			return
		}
	}
	cfg["server"] = ensureScheme(registryURL, "https")
}

func containerdHostTable(cfg map[string]any) (map[string]any, error) {
	raw, exists := cfg["host"]
	if !exists {
		hosts := map[string]any{}
		cfg["host"] = hosts
		return hosts, nil
	}

	hosts, ok := raw.(map[string]any)
	if !ok || hosts == nil {
		return nil, fmt.Errorf("containerd hosts.toml host is %T, want a table", raw)
	}

	return hosts, nil
}

// setContainerdMirrorHost records the satellite endpoint. The proxy only
// serves pull and resolve, so those capabilities are set even when the
// endpoint was already present. Every other field on that host stays.
func setContainerdMirrorHost(hosts map[string]any, endpoint string) error {
	const capabilityKey = "capabilities"

	raw, exists := hosts[endpoint]
	if !exists {
		hosts[endpoint] = map[string]any{
			capabilityKey: []string{"pull", "resolve"},
		}
		return nil
	}

	host, ok := raw.(map[string]any)
	if !ok || host == nil {
		return fmt.Errorf("containerd host %q is %T, want a table", endpoint, raw)
	}
	host[capabilityKey] = []string{"pull", "resolve"}

	return nil
}

func ensureScheme(raw, scheme string) string {
	if hasHTTPScheme(raw) {
		return raw
	}

	return scheme + "://" + raw
}

func hasHTTPScheme(raw string) bool {
	lower := strings.ToLower(raw)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func encodeTOML(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(v); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// replaceFile writes data over path by renaming a temp file in the same
// directory. The previous file stays in place until the rename succeeds.
func replaceFile(path string, data []byte) error {
	mode := os.FileMode(0o644)
	info, err := os.Stat(path)
	if err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".hosts-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	renamed = true

	return nil
}

// configureContainerd updates only the registry config path in containerd main config
func configureContainerd(certDir string) (string, error) {
	bkPath, err := backupFile(containerdConfigPath)
	if err != nil {
		return "", fmt.Errorf("failed to backup containerd config: %w", err)
	}

	cfg, err := loadToml(containerdConfigPath)
	if err != nil {
		return bkPath, err
	}

	// do not overwrite existing config
	plugins := loadNestedMap(cfg, "plugins")
	criImages := loadNestedMap(plugins, "io.containerd.cri.v1.images")
	registryMap := loadNestedMap(criImages, "registry")

	registryMap["config_path"] = certDir

	f, err := os.Create(containerdConfigPath)
	if err != nil {
		return bkPath, fmt.Errorf("failed to open %s for writing: %w", containerdConfigPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		if bkPath != "" {
			if restoreErr := restoreBackup(bkPath, containerdConfigPath); restoreErr != nil {
				return bkPath, fmt.Errorf("failed to write containerd config and rollback failed: %w", restoreErr)
			}
		}
		return bkPath, fmt.Errorf("failed to write containerd config, rolled back: %w", err)
	}

	return bkPath, nil
}

// loadToml loads existing TOML into a flexible type
func loadToml(path string) (map[string]any, error) {
	cfg := make(map[string]any)
	if _, err := os.Stat(path); err == nil {
		if _, err := toml.DecodeFile(path, &cfg); err != nil {
			return nil, fmt.Errorf("failed to parse %s: %w", path, err)
		}
	}
	return cfg, nil
}

func loadNestedMap(parent map[string]any, key string) map[string]any {
	if v, ok := parent[key]; ok {
		if m, ok := v.(map[string]any); ok {
			return m
		}
	}
	newMap := make(map[string]any)
	parent[key] = newMap
	return newMap
}
