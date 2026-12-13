package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	jsonpatch "github.com/evanphx/json-patch"
	"github.com/stretchr/testify/require"
)

func TestConfigMergePatchDocumentKeepsFalse(t *testing.T) {
	t.Parallel()

	const existing = `{
		"app_config": {
			"bring_own_registry": true,
			"use_unsecure": true,
			"encrypt_config": true,
			"log_level": "info",
			"ground_control_url": "https://gc.example",
			"tls": {"skip_verify": true, "ca_file": "/etc/ssl/ca.pem"},
			"metrics": {"collect_cpu": true, "collect_memory": true, "collect_storage": true},
			"direct_delivery": {"enabled": true, "image_dir": "/old"},
			"registry_fallback": {"enabled": true, "registries": ["quay.io"], "runtimes": ["containerd"]},
			"peer_distribution": {"enabled": true, "timeout": "10s", "static_peers": [{"id": "a", "url": "https://a.example"}]},
			"audit": {"enabled": true, "syslog": {"enabled": true}},
			"spiffe": {"enabled": true, "endpoint_socket": "unix:///tmp/agent.sock"}
		},
		"state_config": {"state": "https://harbor.example/state", "auth": {"username": "robot", "password": "secret"}}
	}`
	const patch = `{
		"app_config": {
			"bring_own_registry": false,
			"use_unsecure": false,
			"encrypt_config": false,
			"log_level": "debug",
			"tls": {"skip_verify": false},
			"metrics": {"collect_cpu": false},
			"direct_delivery": {"enabled": false, "image_dir": "/var/lib/rancher/k3s/agent/images"},
			"registry_fallback": {"enabled": false, "registries": ["docker.io"]},
			"peer_distribution": {"enabled": false, "timeout": "30s"}
		}
	}`

	// Re-encoding ConfigMergePatch drops these false flags. The document below
	// has to keep them, which is what UpdateConfig merges.
	document := mustConfigPatch(t, patch)
	require.Contains(t, string(document), `"use_unsecure":false`)
	require.Contains(t, string(document), `"skip_verify":false`)
	require.Contains(t, string(document), `"enabled":false`)

	merged := mustMergePatch(t, existing, document)
	require.False(t, boolAt(t, merged, "app_config", "bring_own_registry"))
	require.False(t, boolAt(t, merged, "app_config", "use_unsecure"))
	require.False(t, boolAt(t, merged, "app_config", "encrypt_config"))
	require.Equal(t, "debug", stringAt(t, merged, "app_config", "log_level"))
	require.Equal(t, "https://gc.example", stringAt(t, merged, "app_config", "ground_control_url"))
	require.False(t, boolAt(t, merged, "app_config", "tls", "skip_verify"))
	require.Equal(t, "/etc/ssl/ca.pem", stringAt(t, merged, "app_config", "tls", "ca_file"))
	require.False(t, boolAt(t, merged, "app_config", "metrics", "collect_cpu"))
	require.True(t, boolAt(t, merged, "app_config", "metrics", "collect_memory"))
	require.True(t, boolAt(t, merged, "app_config", "metrics", "collect_storage"))
	require.False(t, boolAt(t, merged, "app_config", "direct_delivery", "enabled"))
	require.Equal(t, "/var/lib/rancher/k3s/agent/images", stringAt(t, merged, "app_config", "direct_delivery", "image_dir"))
	require.False(t, boolAt(t, merged, "app_config", "registry_fallback", "enabled"))
	require.Equal(t, []any{"docker.io"}, valueAt(t, merged, "app_config", "registry_fallback", "registries"))
	require.Equal(t, []any{"containerd"}, valueAt(t, merged, "app_config", "registry_fallback", "runtimes"))
	require.False(t, boolAt(t, merged, "app_config", "peer_distribution", "enabled"))
	require.Equal(t, "30s", stringAt(t, merged, "app_config", "peer_distribution", "timeout"))
	require.Equal(t, "a", stringAt(t, merged, "app_config", "peer_distribution", "static_peers", "0", "id"))
	require.True(t, boolAt(t, merged, "app_config", "audit", "enabled"))
	require.True(t, boolAt(t, merged, "app_config", "audit", "syslog", "enabled"))
	require.True(t, boolAt(t, merged, "app_config", "spiffe", "enabled"))
	require.Equal(t, "robot", stringAt(t, merged, "state_config", "auth", "username"))
	require.Equal(t, "secret", stringAt(t, merged, "state_config", "auth", "password"))
}

func TestConfigMergePatchDocumentKeepsZeroEmptyAndNull(t *testing.T) {
	t.Parallel()

	const patch = `{
		"app_config": {
			"log_level": "",
			"registry_fallback": {"registries": [], "runtimes": []},
			"peer_distribution": {"retries": 0, "concurrency": 0, "static_peers": [], "gc_peers": []},
			"audit": {"enabled": false, "syslog": {"enabled": false, "file": {"compress": false, "max_size_mb": 0, "path": ""}}},
			"local_registry": {"password": "a&b <secret>", "url": "https://registry.example/v2"}
		},
		"state_config": {"auth": {"password": ""}}
	}`

	document := mustConfigPatch(t, patch)
	require.JSONEq(t, `{
		"app_config": {
			"log_level": "",
			"registry_fallback": {"registries": [], "runtimes": []},
			"peer_distribution": {"retries": 0, "concurrency": 0, "static_peers": [], "gc_peers": []},
			"audit": {"enabled": false, "syslog": {"enabled": false, "file": {"compress": false, "max_size_mb": 0, "path": ""}}},
			"local_registry": {"password": "a&b <secret>", "url": "https://registry.example/v2"}
		},
		"state_config": {"auth": {"password": ""}}
	}`, string(document))
	require.Equal(t, "a&b <secret>", stringAt(t, document, "app_config", "local_registry", "password"))

	const existing = `{
		"app_config": {
			"log_level": "info",
			"ground_control_url": "https://gc.example",
			"registry_fallback": {"enabled": true, "registries": ["quay.io"]},
			"peer_distribution": {"enabled": true, "timeout": "10s", "retries": 2, "static_peers": [{"id": "a", "url": "https://a.example"}]},
			"tls": {"ca_file": "/etc/ssl/ca.pem", "skip_verify": true},
			"use_unsecure": true
		}
	}`
	cleared := mustMergePatch(t, existing, mustConfigPatch(t, `{
		"app_config": {
			"log_level": null,
			"use_unsecure": null,
			"tls": null,
			"registry_fallback": {"registries": []},
			"peer_distribution": {"static_peers": []}
		}
	}`))
	require.NotContains(t, string(cleared), "log_level")
	require.NotContains(t, string(cleared), "use_unsecure")
	require.NotContains(t, string(cleared), "tls")
	require.Equal(t, "https://gc.example", stringAt(t, cleared, "app_config", "ground_control_url"))
	require.True(t, boolAt(t, cleared, "app_config", "registry_fallback", "enabled"))
	require.Empty(t, valueAt(t, cleared, "app_config", "registry_fallback", "registries"))
	require.True(t, boolAt(t, cleared, "app_config", "peer_distribution", "enabled"))
	require.Equal(t, "10s", stringAt(t, cleared, "app_config", "peer_distribution", "timeout"))
	require.Empty(t, valueAt(t, cleared, "app_config", "peer_distribution", "static_peers"))
}

func TestConfigMergePatchDocumentShapes(t *testing.T) {
	t.Parallel()

	t.Run("omitted section stays omitted", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{"state_config":{"state":"https://harbor.example/state"}}`)
		require.JSONEq(t, `{"state_config":{"state":"https://harbor.example/state"}}`, string(document))
	})

	t.Run("explicit null section deletes it", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{"app_config":null}`)
		require.JSONEq(t, `{"app_config":null}`, string(document))
		merged := mustMergePatch(t, `{"app_config":{"log_level":"info"},"state_config":{"state":"x"}}`, document)
		require.NotContains(t, string(merged), "app_config")
		require.Equal(t, "x", stringAt(t, merged, "state_config", "state"))
	})

	t.Run("empty object is a no-op", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{}`)
		require.JSONEq(t, `{}`, string(document))
		merged := mustMergePatch(t, `{"app_config":{"use_unsecure":true}}`, document)
		require.True(t, boolAt(t, merged, "app_config", "use_unsecure"))
	})

	t.Run("unknown keys are omitted", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{
			"ignored": true,
			"app_config": {"use_unsecure": false, "not_a_field": false, "tls": {"skip_verify": false, "extra": 1}}
		}`)
		require.JSONEq(t, `{"app_config":{"tls":{"skip_verify":false},"use_unsecure":false}}`, string(document))
	})

	t.Run("case insensitive keys use the schema name", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{"App_Config":{"Use_Unsecure":false,"Log_Level":"debug"}}`)
		require.JSONEq(t, `{"app_config":{"log_level":"debug","use_unsecure":false}}`, string(document))
	})

	t.Run("duplicate keys keep the last value", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{"app_config":{"use_unsecure":true,"log_level":"info","use_unsecure":false}}`)
		require.JSONEq(t, `{"app_config":{"log_level":"info","use_unsecure":false}}`, string(document))
	})

	t.Run("peer objects keep their own fields", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, `{
			"app_config": {"peer_distribution": {"gc_peers": [
				{"id": "one", "url": "https://one.example", "nope": true, "password": "p&1"},
				{"id": "two", "url": "https://two.example", "tls": {"skip_verify": false}}
			]}}
		}`)
		require.JSONEq(t, `{
			"app_config": {"peer_distribution": {"gc_peers": [
				{"id": "one", "password": "p&1", "url": "https://one.example"},
				{"id": "two", "tls": {"skip_verify": false}, "url": "https://two.example"}
			]}}
		}`, string(document))
	})

	t.Run("document is stable", func(t *testing.T) {
		t.Parallel()
		const patch = `{"app_config":{"use_unsecure":false,"metrics":{"collect_cpu":false}}}`
		once := mustConfigPatch(t, patch)
		twice, err := configMergePatchDocument(once)
		require.NoError(t, err)
		require.JSONEq(t, string(once), string(twice))
	})

	t.Run("whitespace around the object is ignored", func(t *testing.T) {
		t.Parallel()
		document := mustConfigPatch(t, "\n\t {\"app_config\":{\"encrypt_config\":false}} \n")
		require.JSONEq(t, `{"app_config":{"encrypt_config":false}}`, string(document))
	})
}

func TestConfigMergePatchDocumentRejects(t *testing.T) {
	t.Parallel()

	tests := []string{
		"",
		"   ",
		"null",
		"true",
		"false",
		"0",
		`"patch"`,
		"[]",
		"[1, 2]",
		`{"app_config":[]}`,
		`{"app_config":"no"}`,
		`{"app_config":{"use_unsecure":"no"}}`,
		`{"app_config":{"tls":{"skip_verify":"no"}}}`,
		`{"app_config":{"metrics":{"collect_cpu":1}}}`,
		`{"app_config":{"peer_distribution":{"retries":"no"}}}`,
		`{"app_config":{"peer_distribution":{"retries":1.5}}}`,
		`{"app_config":{"direct_delivery":{"enabled":false}}} trailing`,
		"{",
	}
	for _, input := range tests {
		t.Run(strconv.Quote(input), func(t *testing.T) {
			t.Parallel()
			_, err := configMergePatchDocument(json.RawMessage(input))
			require.ErrorIs(t, err, errInvalidConfigPatch)
		})
	}
}

func TestProjectJSONHelpers(t *testing.T) {
	t.Parallel()

	t.Run("embedded fields promote and outer names win", func(t *testing.T) {
		t.Parallel()
		type inner struct {
			Name  string `json:"name"`
			Extra bool   `json:"extra"`
		}
		type outer struct {
			inner
			Name bool `json:"name"`
		}
		out := mustProject(t, `{"name":false,"extra":false,"nope":1}`, reflect.TypeOf(outer{}))
		require.JSONEq(t, `{"extra":false,"name":false}`, string(out))
	})

	t.Run("ambiguous case fold is omitted", func(t *testing.T) {
		t.Parallel()
		type sample struct {
			Lower string `json:"aa"`
			Upper string `json:"AA"`
		}
		out := mustProject(t, `{"Aa":"nope","aa":"lower","AA":"upper"}`, reflect.TypeOf(sample{}))
		require.JSONEq(t, `{"AA":"upper","aa":"lower"}`, string(out))
	})

	t.Run("ignored and unexported fields are omitted", func(t *testing.T) {
		t.Parallel()
		type sample struct {
			Enabled bool `json:"enabled"`
			hidden  string
			Present bool `json:"-"`
		}
		// The read keeps the unexported field, which the projector must ignore.
		require.Equal(t, "x", sample{hidden: "x"}.hidden)
		out := mustProject(t, `{"enabled":false,"hidden":"x","Present":true}`, reflect.TypeOf(sample{}))
		require.JSONEq(t, `{"enabled":false}`, string(out))
	})

	t.Run("pointer zero and null are kept", func(t *testing.T) {
		t.Parallel()
		type sample struct {
			Retries *int `json:"retries"`
		}
		zero := mustProject(t, `{"retries":0}`, reflect.TypeOf(sample{}))
		require.JSONEq(t, `{"retries":0}`, string(zero))
		deleted := mustProject(t, `{"retries":null}`, reflect.TypeOf(sample{}))
		require.JSONEq(t, `{"retries":null}`, string(deleted))
	})

	t.Run("free form values keep false", func(t *testing.T) {
		t.Parallel()
		type sample struct {
			Labels any            `json:"labels"`
			Pairs  map[string]int `json:"pairs"`
		}
		out := mustProject(t, `{"labels":{"on":false},"pairs":{"left":0,"right":1}}`, reflect.TypeOf(sample{}))
		require.JSONEq(t, `{"labels":{"on":false},"pairs":{"left":0,"right":1}}`, string(out))
	})
}

func TestUpdateConfigRejectsPatchBeforeDatabase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  string
		body    string
		message string
	}{
		{name: "empty body", config: "edge", body: "", message: "Invalid request body"},
		{name: "array body", config: "edge", body: `[]`, message: "Invalid request body"},
		{name: "false flag with wrong type", config: "edge", body: `{"app_config":{"use_unsecure":"no"}}`, message: "Invalid request body"},
		{name: "invalid name", config: "Bad", body: `{"app_config":{"use_unsecure":false}}`, message: "invalid or empty config_name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			server, mock := newMockServer(t)
			req := httptest.NewRequest(http.MethodPatch, "/api/configs/"+tt.config, strings.NewReader(tt.body))
			rr := httptest.NewRecorder()
			server.UpdateConfig(rr, req, tt.config)

			require.Equal(t, http.StatusBadRequest, rr.Code)
			require.Contains(t, rr.Body.String(), tt.message)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func FuzzConfigMergePatchDocument(f *testing.F) {
	seeds := []string{
		`{}`,
		`{"app_config":null}`,
		`{"app_config":{"use_unsecure":false}}`,
		`{"app_config":{"log_level":"","peer_distribution":{"retries":0,"gc_peers":[]}}}`,
		`{"App_Config":{"Use_Unsecure":false,"nope":1}}`,
		`{"state_config":{"auth":{"password":"a&b"}}}`,
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		document, err := configMergePatchDocument(json.RawMessage(raw))
		if err != nil {
			require.ErrorIs(t, err, errInvalidConfigPatch)
			return
		}
		require.True(t, json.Valid(document))
		require.NotEmpty(t, document)
		require.Equal(t, byte('{'), bytes.TrimSpace(document)[0])

		again, err := configMergePatchDocument(document)
		require.NoError(t, err)
		require.JSONEq(t, string(document), string(again))

		merged, err := jsonpatch.MergePatch([]byte(`{"app_config":{"use_unsecure":true,"log_level":"info"}}`), document)
		require.NoError(t, err)
		require.True(t, json.Valid(merged))

		var decoded ConfigMergePatch
		require.NoError(t, json.Unmarshal(document, &decoded))
	})
}

func mustConfigPatch(t *testing.T, raw string) json.RawMessage {
	t.Helper()
	document, err := configMergePatchDocument(json.RawMessage(raw))
	require.NoError(t, err)
	return document
}

func mustMergePatch(t *testing.T, doc string, patch json.RawMessage) []byte {
	t.Helper()
	merged, err := jsonpatch.MergePatch([]byte(doc), patch)
	require.NoError(t, err)
	return merged
}

func mustProject(t *testing.T, raw string, typ reflect.Type) json.RawMessage {
	t.Helper()
	out, err := projectJSON(json.RawMessage(raw), typ)
	require.NoError(t, err)
	return out
}

func valueAt(t *testing.T, doc []byte, path ...string) any {
	t.Helper()
	var cur any
	require.NoError(t, json.Unmarshal(doc, &cur))
	for _, key := range path {
		switch node := cur.(type) {
		case map[string]any:
			next, ok := node[key]
			require.Truef(t, ok, "missing %s in %s", key, path)
			cur = next
		case []any:
			index, err := strconv.Atoi(key)
			require.NoError(t, err)
			require.Greater(t, len(node), index)
			cur = node[index]
		default:
			t.Fatalf("path %s stopped at %T", path, cur)
		}
	}
	return cur
}

func boolAt(t *testing.T, doc []byte, path ...string) bool {
	t.Helper()
	value, ok := valueAt(t, doc, path...).(bool)
	require.Truef(t, ok, "path %s is not a bool", path)
	return value
}

func stringAt(t *testing.T, doc []byte, path ...string) string {
	t.Helper()
	value, ok := valueAt(t, doc, path...).(string)
	require.Truef(t, ok, "path %s is not a string", path)
	return value
}
