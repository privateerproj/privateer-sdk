package harness

import (
	"context"
	"fmt"

	"github.com/gemaraproj/grc-store-clientkit/hub"
	"github.com/privateerproj/privateer-sdk/internal/auth"
	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/spf13/cobra"
)

// loginCmd returns `pvtr login` — an interactive OIDC device-grant against
// the hub's advertised auth server, storing a token `pvtr publish` reads. The
// hub + its OIDC coordinates come from discovery against the configured hub
// (the hub-url config key / PVTR_HUB_URL), so the user supplies no URLs. CI does
// not use this — it sets PVTR_TOKEN instead.
func loginCmd(writerFn func() Writer) *cobra.Command {
	loginCmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to grc.store (OIDC device grant) for `pvtr publish`.",
		Long: "Run an OAuth 2.0 device-authorization flow against the auth server the hub " +
			"advertises (hub-url config / PVTR_HUB_URL → discovery → oidc_issuer / oidc_cli_client_id) " +
			"and store the token so `pvtr publish` can authenticate. In CI, set PVTR_TOKEN instead of logging in.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runLogin(cmd.Context(), writerFn())
		},
	}
	return loginCmd
}

func flushAuthOutput(writer Writer, retErr *error) {
	if flushErr := writer.Flush(); flushErr != nil && *retErr == nil {
		*retErr = &ExitCodeError{Code: InternalError, Err: fmt.Errorf("flushing output: %w", flushErr)}
	}
}

func runLogin(ctx context.Context, writer Writer) (retErr error) {
	defer flushAuthOutput(writer, &retErr)
	if ctx == nil {
		ctx = context.Background()
	}
	// An unreadable config would silently fall back to the public hub.
	if err := install.EnsureConfigLoaded(); err != nil {
		return err
	}
	if err := oci.CheckHubURL(oci.HubURL()); err != nil {
		return err
	}
	disco, err := hub.Discover(ctx, oci.HubURL())
	if err != nil {
		return fmt.Errorf("hub discovery (hub %s): %w", oci.HubURL(), err)
	}
	if disco.OIDCIssuer == "" {
		return fmt.Errorf("the hub at %s does not advertise an OIDC issuer; `pvtr login` is not supported there", oci.HubURL())
	}
	issuer, err := auth.Login(ctx, disco.OIDCIssuer, disco.OIDCCLIClientID, writer)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "Logged in to %s.\n", issuer); err != nil {
		return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("writing output: %w", err)}
	}
	return nil
}

// logoutCmd returns `pvtr logout` — forgets the stored credentials for the
// hub's issuer, or with --all every stored credential, without contacting
// the hub.
func logoutCmd(writerFn func() Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Forget stored grc.store credentials.",
		Long: "Forget the credentials `pvtr login` stored for the issuer the hub advertises " +
			"(hub-url config / PVTR_HUB_URL → discovery → oidc_issuer). This needs the hub: when it " +
			"cannot be reached, or advertises no issuer, nothing is removed and logout fails.\n\n" +
			"With --all, every stored pvtr credential is forgotten without contacting the hub, " +
			"for example to drop a leaked token while the hub is down.\n\n" +
			"Either way the tokens are only deleted from this machine. They are not revoked, so a " +
			"leaked refresh token stays valid at the identity provider until it expires or is revoked there.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			all, err := cmd.Flags().GetBool("all")
			if err != nil {
				return err
			}
			if all {
				return runLogoutAll(writerFn())
			}
			return runLogout(cmd.Context(), writerFn())
		},
	}
	cmd.Flags().Bool("all", false, "Forget every stored pvtr credential, without contacting the hub")
	return cmd
}

// logoutAllHint is how a logout that cannot learn the issuer points at --all.
const logoutAllHint = "run `pvtr logout --all` to forget every stored credential without contacting the hub"

func runLogout(ctx context.Context, writer Writer) (retErr error) {
	defer flushAuthOutput(writer, &retErr)
	if ctx == nil {
		ctx = context.Background()
	}
	// An unreadable config would silently fall back to the public hub, so
	// the issuer looked up would be the wrong one.
	if err := install.EnsureConfigLoaded(); err != nil {
		return err
	}
	// The store holds tokens for every issuer, so only the hub's own entry is
	// removed. If the issuer cannot be learned, fail and remove nothing: a
	// mistyped or hostile hub-url must not log the user out of everything.
	disco, err := hub.Discover(ctx, oci.HubURL())
	if err != nil {
		return fmt.Errorf("hub discovery: %w; %s", err, logoutAllHint)
	}
	if disco.OIDCIssuer == "" {
		return fmt.Errorf("the hub at %s does not advertise an OIDC issuer, so pvtr cannot tell which credentials to forget; %s", oci.HubURL(), logoutAllHint)
	}
	if err := auth.Logout(disco.OIDCIssuer); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(writer, "Logged out."); err != nil {
		return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("writing output: %w", err)}
	}
	return nil
}

// runLogoutAll forgets every stored pvtr credential without contacting the hub.
func runLogoutAll(writer Writer) (retErr error) {
	defer flushAuthOutput(writer, &retErr)
	path, err := auth.LogoutAll()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(writer, "Forgot every stored pvtr credential (%s).\nLogged out.\n", path); err != nil {
		return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("writing output: %w", err)}
	}
	return nil
}
