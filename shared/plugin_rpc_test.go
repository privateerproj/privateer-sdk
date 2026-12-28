package shared

import (
	"errors"
	"testing"

	hcplugin "github.com/hashicorp/go-plugin"
)

// stubPlugin is a plugin whose Start returns what a test set.
type stubPlugin struct {
	code int
	err  error
}

func (p stubPlugin) Start() (int, error) { return p.code, p.err }

// dispense connects a host to impl over go-plugin's in-process RPC, which is
// the wire a real host and plugin use, and returns the host's side of it.
func dispense(t *testing.T, impl Pluginer) Pluginer {
	t.Helper()
	client, _ := hcplugin.TestPluginRPCConn(t, map[string]hcplugin.Plugin{PluginName: &Plugin{Impl: impl}}, nil)
	t.Cleanup(func() {
		_ = client.Close()
	})
	raw, err := client.Dispense(PluginName)
	if err != nil {
		t.Fatalf("Dispense: %v", err)
	}
	host, ok := raw.(Pluginer)
	if !ok {
		t.Fatalf("dispensed %T, which is not a Pluginer", raw)
	}
	return host
}

// What a plugin's Start returns reaches the host unchanged over RPC: the exit
// code, and the error as text.
func TestPluginRPC_StartCarriesTheCodeAndTheError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		code    int
		err     error
		wantErr string
	}{
		{"a pass", TestPass, nil, ""},
		{"a failure with no error", TestFail, nil, ""},
		{"an abort", Aborted, nil, ""},
		{"a failure with a reason", TestFail, errors.New("2 controls failed"), "2 controls failed"},
		{"an internal error", InternalError, errors.New("could not read the catalog"), "could not read the catalog"},
		{"a code that is not canonical", 42, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, err := dispense(t, stubPlugin{code: tc.code, err: tc.err}).Start()
			if code != tc.code {
				t.Errorf("code = %d, want %d", code, tc.code)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("error = %v, want none", err)
			case tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr):
				t.Errorf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// If the plugin cannot be reached, the host gets InternalError and the error,
// not a pass.
func TestPluginRPC_LostConnectionIsAnInternalError(t *testing.T) {
	client, _ := hcplugin.TestPluginRPCConn(t, map[string]hcplugin.Plugin{PluginName: &Plugin{Impl: stubPlugin{}}}, nil)
	raw, err := client.Dispense(PluginName)
	if err != nil {
		t.Fatal(err)
	}
	host := raw.(Pluginer)

	_ = client.Close()

	code, err := host.Start()
	if code != InternalError || err == nil {
		t.Fatalf("Start on a closed connection = %d, %v; want InternalError and an error", code, err)
	}
}

// The server side wraps the implementation it is given, and the client side
// speaks to a connection, which is what the two methods of Plugin are for.
func TestPlugin_ServerAndClient(t *testing.T) {
	impl := stubPlugin{code: TestFail}
	server, err := (&Plugin{Impl: impl}).Server(nil)
	if err != nil {
		t.Fatalf("Server: %v", err)
	}
	rpcServer, ok := server.(*PluginRPCServer)
	if !ok || rpcServer.Impl != impl {
		t.Fatalf("Server returned %#v, want a PluginRPCServer around the implementation", server)
	}

	var resp StartResponse
	if err := rpcServer.Start(nil, &resp); err != nil || resp.ExitCode != TestFail || resp.Err != "" {
		t.Errorf("PluginRPCServer.Start = %v, %+v", err, resp)
	}
}

// The server never returns the plugin's error as an RPC error: that would hide
// the exit code. It carries both in the response.
func TestPluginRPCServer_StartKeepsBothCodeAndError(t *testing.T) {
	server := &PluginRPCServer{Impl: stubPlugin{code: TestFail, err: errors.New("boom")}}
	var resp StartResponse
	if err := server.Start(nil, &resp); err != nil {
		t.Fatalf("Start returned an RPC error %v, want the error carried in the response", err)
	}
	if resp.ExitCode != TestFail || resp.Err != "boom" {
		t.Errorf("response = %+v, want code %d and error boom", resp, TestFail)
	}
}
