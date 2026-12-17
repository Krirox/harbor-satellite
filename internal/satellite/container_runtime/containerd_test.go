package runtime

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BurntSushi/toml"
)

// Regression for issue 752. Decoding hosts.toml into a struct that only stores
// capabilities dropped skip_verify, certificates, and headers, and replaced server.
const preservedHostsTOML = `# operator note
extra = "keep"
server = "https://registry-1.docker.io"

[host."https://mirror.example.com"]
  capabilities = ["pull", "resolve", "push"]
  skip_verify = true
  override_path = true
  ca = "/etc/ssl/certs/mirror.pem"
  dial_timeout = "5s"

[host."https://mirror.example.com".header]
  Authorization = ["Bearer secret-token"]

[host."https://mirror.example.com".client]
  cert = "/etc/certs/client.pem"
  key = "/etc/certs/client.key"

[host."http://127.0.0.1:5000"]
  capabilities = ["pull"]
  skip_verify = true

[host."http://10.0.0.8:5000"]
  capabilities = []
  skip_verify = false
  retries = 0
`

func TestWriteContainerdHostsFilePreservesSettings(t *testing.T) {
	path := writeHostsFixture(t, preservedHostsTOML)

	if err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}

	backup, err := os.ReadFile(singleBackup(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(backup, []byte(preservedHostsTOML)) {
		t.Fatalf("backup = %q, want the original file", backup)
	}

	assertPreservedHosts(t, path)

	if err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}
	assertPreservedHosts(t, path)
}

func assertPreservedHosts(t *testing.T, path string) {
	t.Helper()

	doc := tomlDoc(t, path)
	if got := tomlString(t, doc, "server"); got != "https://registry-1.docker.io" {
		t.Fatalf("server = %q", got)
	}
	if got := tomlString(t, doc, "extra"); got != "keep" {
		t.Fatalf("extra = %q", got)
	}

	hosts := tomlHosts(t, doc)
	if len(hosts) != 4 {
		t.Fatalf("hosts = %d, want 4", len(hosts))
	}

	mirror := tomlHost(t, doc, "https://mirror.example.com")
	if got, want := tomlStrings(t, mirror["capabilities"]), []string{"pull", "resolve", "push"}; !slices.Equal(got, want) {
		t.Fatalf("mirror capabilities = %#v, want %#v", got, want)
	}
	if !tomlBool(t, mirror, "skip_verify") {
		t.Fatal("mirror skip_verify = false")
	}
	if !tomlBool(t, mirror, "override_path") {
		t.Fatal("mirror override_path = false")
	}
	if got := tomlString(t, mirror, "ca"); got != "/etc/ssl/certs/mirror.pem" {
		t.Fatalf("ca = %q", got)
	}
	if got := tomlString(t, mirror, "dial_timeout"); got != "5s" {
		t.Fatalf("dial_timeout = %q", got)
	}

	header := tomlTable(t, mirror, "header")
	if got, want := tomlStrings(t, header["Authorization"]), []string{"Bearer secret-token"}; !slices.Equal(got, want) {
		t.Fatalf("Authorization = %#v, want %#v", got, want)
	}
	client := tomlTable(t, mirror, "client")
	if got := tomlString(t, client, "cert"); got != "/etc/certs/client.pem" {
		t.Fatalf("client cert = %q", got)
	}
	if got := tomlString(t, client, "key"); got != "/etc/certs/client.key" {
		t.Fatalf("client key = %q", got)
	}

	local := tomlHost(t, doc, "http://127.0.0.1:5000")
	if got, want := tomlStrings(t, local["capabilities"]), []string{"pull"}; !slices.Equal(got, want) {
		t.Fatalf("local capabilities = %#v, want %#v", got, want)
	}
	if !tomlBool(t, local, "skip_verify") {
		t.Fatal("local skip_verify = false")
	}

	disabled := tomlHost(t, doc, "http://10.0.0.8:5000")
	if _, ok := disabled["capabilities"]; !ok {
		t.Fatal("empty capabilities key was dropped")
	}
	if got := tomlStrings(t, disabled["capabilities"]); len(got) != 0 {
		t.Fatalf("empty capabilities = %#v", got)
	}
	if tomlBool(t, disabled, "skip_verify") {
		t.Fatal("skip_verify = false was dropped or flipped")
	}
	if got := tomlInt(t, disabled, "retries"); got != 0 {
		t.Fatalf("retries = %d", got)
	}

	satellite := tomlHost(t, doc, "http://127.0.0.1:8585")
	if got, want := tomlStrings(t, satellite["capabilities"]), []string{"pull", "resolve"}; !slices.Equal(got, want) {
		t.Fatalf("satellite capabilities = %#v, want %#v", got, want)
	}
	if _, ok := satellite["skip_verify"]; ok {
		t.Fatal("new satellite host inherited skip_verify")
	}
}

func TestWriteContainerdHostsFileUpdatesExistingSatelliteHost(t *testing.T) {
	const original = `server = "https://registry-1.docker.io"

[host."http://127.0.0.1:8585"]
  capabilities = ["push"]
  skip_verify = true
  ca = "/etc/ssl/certs/satellite.pem"

[host."http://127.0.0.1:8585".header]
  X-Satellite = ["1"]
`
	path := writeHostsFixture(t, original)
	if err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}

	doc := tomlDoc(t, path)
	if got := tomlString(t, doc, "server"); got != "https://registry-1.docker.io" {
		t.Fatalf("server = %q", got)
	}
	if len(tomlHosts(t, doc)) != 1 {
		t.Fatalf("hosts = %d, want 1", len(tomlHosts(t, doc)))
	}

	satellite := tomlHost(t, doc, "http://127.0.0.1:8585")
	if got, want := tomlStrings(t, satellite["capabilities"]), []string{"pull", "resolve"}; !slices.Equal(got, want) {
		t.Fatalf("capabilities = %#v, want %#v", got, want)
	}
	if !tomlBool(t, satellite, "skip_verify") {
		t.Fatal("skip_verify was dropped")
	}
	if got := tomlString(t, satellite, "ca"); got != "/etc/ssl/certs/satellite.pem" {
		t.Fatalf("ca = %q", got)
	}
	header := tomlTable(t, satellite, "header")
	if got, want := tomlStrings(t, header["X-Satellite"]), []string{"1"}; !slices.Equal(got, want) {
		t.Fatalf("X-Satellite = %#v, want %#v", got, want)
	}
}

func TestWriteContainerdHostsFileServer(t *testing.T) {
	tests := []struct {
		name        string
		initial     *string
		registry    string
		endpoint    string
		wantServer  string
		wantHostKey string
	}{
		{
			name:        "new file defaults the server and the endpoint scheme",
			registry:    "quay.io",
			endpoint:    "127.0.0.1:8585",
			wantServer:  "https://quay.io",
			wantHostKey: "http://127.0.0.1:8585",
		},
		{
			name:        "new file keeps an explicit registry and endpoint scheme",
			registry:    "http://192.168.1.5:5000",
			endpoint:    "https://127.0.0.1:8585",
			wantServer:  "http://192.168.1.5:5000",
			wantHostKey: "https://127.0.0.1:8585",
		},
		{
			name:        "scheme check is case insensitive",
			registry:    "HTTPS://ghcr.io",
			endpoint:    "HTTP://127.0.0.1:8585",
			wantServer:  "HTTPS://ghcr.io",
			wantHostKey: "HTTP://127.0.0.1:8585",
		},
		{
			name:        "empty file gets a server and endpoint",
			initial:     ptr(""),
			registry:    "docker.io",
			endpoint:    "127.0.0.1:8585",
			wantServer:  "https://docker.io",
			wantHostKey: "http://127.0.0.1:8585",
		},
		{
			name:        "blank server is filled",
			initial:     ptr(`server = "   "` + "\n"),
			registry:    "docker.io",
			endpoint:    "10.0.0.1:8585",
			wantServer:  "https://docker.io",
			wantHostKey: "http://10.0.0.1:8585",
		},
		{
			name:        "explicit http server stays",
			initial:     ptr("server = \"http://192.168.1.5:5000\"\n"),
			registry:    "docker.io",
			endpoint:    "127.0.0.1:8585",
			wantServer:  "http://192.168.1.5:5000",
			wantHostKey: "http://127.0.0.1:8585",
		},
		{
			name:        "ipv6 endpoint is bracketed",
			registry:    "example.com",
			endpoint:    "[::1]:8585",
			wantServer:  "https://example.com",
			wantHostKey: "http://[::1]:8585",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "hosts.toml")
			if tt.initial != nil {
				if err := os.WriteFile(path, []byte(*tt.initial), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if err := writeContainerdHostsFile(path, tt.registry, tt.endpoint); err != nil {
				t.Fatal(err)
			}

			if tt.initial == nil {
				matches, err := filepath.Glob(path + ".bak.*")
				if err != nil {
					t.Fatal(err)
				}
				if len(matches) != 0 {
					t.Fatalf("backed up a missing file: %v", matches)
				}
			}

			doc := tomlDoc(t, path)
			if got := tomlString(t, doc, "server"); got != tt.wantServer {
				t.Fatalf("server = %q, want %q", got, tt.wantServer)
			}
			satellite := tomlHost(t, doc, tt.wantHostKey)
			if got, want := tomlStrings(t, satellite["capabilities"]), []string{"pull", "resolve"}; !slices.Equal(got, want) {
				t.Fatalf("capabilities = %#v, want %#v", got, want)
			}
		})
	}
}

func TestWriteContainerdHostsFileFillsMissingServer(t *testing.T) {
	const original = `[host."https://mirror.example.com"]
  capabilities = ["pull"]
  skip_verify = true
`
	path := writeHostsFixture(t, original)
	if err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}

	doc := tomlDoc(t, path)
	if got := tomlString(t, doc, "server"); got != "https://docker.io" {
		t.Fatalf("server = %q", got)
	}
	mirror := tomlHost(t, doc, "https://mirror.example.com")
	if got, want := tomlStrings(t, mirror["capabilities"]), []string{"pull"}; !slices.Equal(got, want) {
		t.Fatalf("mirror capabilities = %#v, want %#v", got, want)
	}
	if !tomlBool(t, mirror, "skip_verify") {
		t.Fatal("skip_verify was dropped")
	}
	if len(tomlHosts(t, doc)) != 2 {
		t.Fatalf("hosts = %d, want 2", len(tomlHosts(t, doc)))
	}
}

func TestWriteContainerdHostTomlKeepsRegistryDirectory(t *testing.T) {
	root := t.TempDir()
	if err := writeContainerdHostInDir(root, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "docker.io")
	doc := tomlDoc(t, filepath.Join(dir, "hosts.toml"))
	if got := tomlString(t, doc, "server"); got != "https://docker.io" {
		t.Fatalf("server = %q", got)
	}
	satellite := tomlHost(t, doc, "http://127.0.0.1:8585")
	if got, want := tomlStrings(t, satellite["capabilities"]), []string{"pull", "resolve"}; !slices.Equal(got, want) {
		t.Fatalf("capabilities = %#v, want %#v", got, want)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "hosts.toml" {
		names := make([]string, len(entries))
		for i, entry := range entries {
			names[i] = entry.Name()
		}
		t.Fatalf("directory entries = %v, want hosts.toml only", names)
	}
}

func TestWriteContainerdHostsFileKeepsNonStringServer(t *testing.T) {
	path := writeHostsFixture(t, "server = 5\n")
	if err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585"); err != nil {
		t.Fatal(err)
	}

	doc := tomlDoc(t, path)
	if _, ok := doc["server"].(string); ok {
		t.Fatalf("server became a string: %#v", doc["server"])
	}
	if got := tomlInt(t, doc, "server"); got != 5 {
		t.Fatalf("server = %d", got)
	}
	satellite := tomlHost(t, doc, "http://127.0.0.1:8585")
	if got, want := tomlStrings(t, satellite["capabilities"]), []string{"pull", "resolve"}; !slices.Equal(got, want) {
		t.Fatalf("capabilities = %#v, want %#v", got, want)
	}
}

func TestWriteContainerdHostsFileLeavesFileUntouched(t *testing.T) {
	tests := []struct {
		name    string
		initial string
	}{
		{name: "invalid toml", initial: "server = [\n"},
		{name: "host is not a table", initial: "server = \"https://registry-1.docker.io\"\nhost = \"broken\"\n"},
		{
			name: "satellite host is not a table",
			initial: "server = \"https://registry-1.docker.io\"\n\n" +
				"[host]\n\"http://127.0.0.1:8585\" = \"broken\"\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeHostsFixture(t, tt.initial)
			err := writeContainerdHostsFile(path, "docker.io", "127.0.0.1:8585")
			if err == nil {
				t.Fatal("expected an error")
			}

			got, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if !bytes.Equal(got, []byte(tt.initial)) {
				t.Fatalf("file changed to %q", got)
			}
		})
	}
}

func writeHostsFixture(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "hosts.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func singleBackup(t *testing.T, path string) string {
	t.Helper()

	matches, err := filepath.Glob(path + ".bak.*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("backups = %v", matches)
	}

	return matches[0]
}

func tomlDoc(t *testing.T, path string) map[string]any {
	t.Helper()

	var doc map[string]any
	if _, err := toml.DecodeFile(path, &doc); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}

	return doc
}

func tomlHosts(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	return tomlTable(t, doc, "host")
}

func tomlHost(t *testing.T, doc map[string]any, name string) map[string]any {
	t.Helper()

	hosts := tomlHosts(t, doc)
	entry, ok := hosts[name].(map[string]any)
	if !ok {
		t.Fatalf("host %s = %T", name, hosts[name])
	}

	return entry
}

func tomlTable(t *testing.T, table map[string]any, key string) map[string]any {
	t.Helper()

	nested, ok := table[key].(map[string]any)
	if !ok {
		t.Fatalf("%s = %T", key, table[key])
	}

	return nested
}

func tomlString(t *testing.T, table map[string]any, key string) string {
	t.Helper()

	value, ok := table[key].(string)
	if !ok {
		t.Fatalf("%s = %T", key, table[key])
	}

	return value
}

func tomlBool(t *testing.T, table map[string]any, key string) bool {
	t.Helper()

	value, ok := table[key].(bool)
	if !ok {
		t.Fatalf("%s = %T", key, table[key])
	}

	return value
}

func tomlInt(t *testing.T, table map[string]any, key string) int64 {
	t.Helper()

	switch value := table[key].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	default:
		t.Fatalf("%s = %T", key, table[key])
		return 0
	}
}

func tomlStrings(t *testing.T, value any) []string {
	t.Helper()

	switch list := value.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for i, item := range list {
			text, ok := item.(string)
			if !ok {
				t.Fatalf("item %d = %T", i, item)
			}
			out = append(out, text)
		}

		return out
	default:
		t.Fatalf("string list = %T", value)
		return nil
	}
}

func ptr(value string) *string {
	return &value
}
