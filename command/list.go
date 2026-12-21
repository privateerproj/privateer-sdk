package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/internal/manifest"
	"github.com/privateerproj/privateer-sdk/internal/oci"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Writer is an interface for output operations that supports writing and flushing.
type Writer interface {
	io.Writer
	Flush() error
}

// GetListCmd returns the list command with flags registered.
// writerFn is called at command execution time, so the writer can be
// initialized lazily (e.g. in a PersistentPreRun hook).
//
// Deprecated: use harness.GetListCmd instead. This will be removed once the
// pvtr CLI migrates to the command/harness import path.
func GetListCmd(writerFn func() Writer) *cobra.Command {
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "Consult the Charts! List all plugins that have been installed.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			// An unreadable config would read as require-signed-plugins off,
			// so list would not mark the plugins run refuses.
			if err := install.EnsureConfigLoaded(); err != nil {
				return &ExitCodeError{Code: BadUsage, Err: err}
			}
			writer := writerFn()
			err := writeList(cmd.Context(), writer)
			if flushErr := writer.Flush(); flushErr != nil {
				err = errors.Join(err, fmt.Errorf("flushing plugin list: %w", flushErr))
			}
			if err != nil {
				return &ExitCodeError{Code: InternalError, Err: err}
			}
			return nil
		},
	}
	SetListCmdFlags(listCmd)
	return listCmd
}

// SetListCmdFlags registers the standard list flags on the given command.
//
// Deprecated: use harness.SetListCmdFlags instead. This will be removed once the
// pvtr CLI migrates to the command/harness import path.
func SetListCmdFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().BoolP("all", "a", false, "Review the Fleet! List all plugins that have been installed or requested in the current config")
	_ = viper.BindPFlag("all", cmd.PersistentFlags().Lookup("all"))

	cmd.PersistentFlags().Bool("installed", false, "List only plugins that are installed locally")
	_ = viper.BindPFlag("installed", cmd.PersistentFlags().Lookup("installed"))

	cmd.PersistentFlags().Bool("installable", false, "List plugins published to grc.store that are available to install")
	_ = viper.BindPFlag("installable", cmd.PersistentFlags().Lookup("installable"))

	cmd.MarkFlagsMutuallyExclusive("all", "installed", "installable")
}

func writeInstallablePlugins(ctx context.Context, writer io.Writer, local []*PluginPkg) error {
	remote, err := fetchInstallablePlugins(ctx)
	if err != nil {
		return fmt.Errorf("loading installable plugins: %w", err)
	}
	if err := renderInstallableList(writer, remote, local, oci.HubURL()); err != nil {
		return fmt.Errorf("writing installable plugin list: %w", err)
	}
	return nil
}

// renderInstallableList writes the "Plugins that can be installed:" block.
// Extracted from writeInstallablePlugins so tests can drive it without a
// network call by supplying pre-fetched remote and local slices.
// When every remote plugin is already installed (or the remote list is empty),
// an explicit empty-state message is printed so the user knows where we looked
// rather than seeing a header with nothing beneath it.
func renderInstallableList(writer io.Writer, remote, local []*PluginPkg, hubURL string) error {
	if _, err := fmt.Fprintln(writer, "Plugins that can be installed:"); err != nil {
		return err
	}
	printed := 0
	for _, vp := range remote {
		if !Contains(local, vp.Name) {
			if _, err := fmt.Fprintf(writer, "  - %s\n", vp.Name); err != nil {
				return err
			}
			printed++
		}
	}
	if printed == 0 {
		// Nothing left to offer. Distinguish "the hub published nothing" (fresh
		// hub or API shape-drift) from "everything is already installed" — a
		// blank list under the header is confusing either way.
		if len(remote) == 0 {
			_, err := fmt.Fprintf(writer, "  (no plugins published on %s yet)\n", hubURL)
			return err
		}
		_, err := fmt.Fprintln(writer, "  (all published plugins are already installed)")
		return err
	}
	return nil
}

func writeList(ctx context.Context, writer io.Writer) error {
	local, err := loadLocalPlugins()
	if err != nil {
		return err
	}
	if viper.GetBool("installable") {
		return writeInstallablePlugins(ctx, writer, local)
	}
	plugins := local
	if !viper.GetBool("installed") {
		plugins = mergePluginLists(getRequestedPlugins(), local)
		if viper.GetBool("all") {
			plugins = appendRemotePlugins(ctx, plugins)
		}
	}
	markRefused(plugins)
	if err := renderPluginDetails(writer, plugins); err != nil {
		return fmt.Errorf("writing plugin list: %w", err)
	}
	return nil
}

// markRefused runs the same check `pvtr run` applies to each installed plugin,
// so list shows a plugin run would refuse as refused, not as installed.
func markRefused(plugins []*PluginPkg) {
	requireSigned := config.RequireSignedPlugins()
	for _, pluginPkg := range plugins {
		if pluginPkg.entry == nil || pluginPkg.Error != nil {
			continue
		}
		if err := verifyInstalledBinary(pluginPkg.entry, pluginPkg.Path, requireSigned); err != nil {
			pluginPkg.Error = err
			pluginPkg.Installed = false
		}
	}
}

// installedStatus renders the Installed column. A plugin refused by the
// verification check is shown as "refused", not "false": it is on disk, and
// reinstalling is the fix, not installing.
func installedStatus(pluginPkg *PluginPkg) string {
	if errors.Is(pluginPkg.Error, ErrPluginVerification) {
		return "refused"
	}
	return strconv.FormatBool(pluginPkg.Installed)
}

// renderPluginDetails writes the plugin table. Extracted from writePluginDetails
// so tests can drive it without viper/config setup by supplying a plugin slice.
//
// Rows are de-duplicated by name+version: getRequestedPlugins emits one entry
// per service (needed so Run has the right --service context), so two services
// sharing the same plugin+version would otherwise print repeat rows. Two
// services pinning different versions still each show (distinct rowKey).
func renderPluginDetails(writer io.Writer, plugins []*PluginPkg) error {
	if _, err := fmt.Fprintln(writer, "| Plugin \t | Version \t | Installed \t| In Current Config \t|"); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, pluginPkg := range plugins {
		version := resolvedVersion(pluginPkg)
		rowKey := pluginPkg.Name + "@" + version
		if seen[rowKey] {
			continue
		}
		seen[rowKey] = true
		if version == "" {
			version = "-" // unpinned (latest) or not installed
		}
		if _, err := fmt.Fprintf(writer, "| %s \t | %s \t | %s \t| %t \t|\n", pluginPkg.Name, version, installedStatus(pluginPkg), pluginPkg.Requested); err != nil {
			return err
		}
	}
	return nil
}

// getRequestedPlugins returns one PluginPkg per service in the config. Each
// service gets its own entry (and its own exec.Cmd with the correct --service
// flag), even when two services share the same plugin+version. This is required
// so Run invokes the plugin once per service with the right service context.
func getRequestedPlugins() []*PluginPkg {
	services := config.GetServices()
	var out []*PluginPkg
	for serviceName := range services {
		pluginName := config.GetServicePlugin(serviceName)
		version := config.GetServiceVersion(serviceName)
		pluginPkg := NewPluginPkg(pluginName, version, serviceName)
		pluginPkg.Requested = true
		out = append(out, pluginPkg)
	}
	return out
}

// getLocalPlugins is the best-effort local inventory used by GetPlugins.
func getLocalPlugins() []*PluginPkg {
	plugins, _ := loadLocalPlugins()
	return plugins
}

// loadLocalPlugins reads the installed inventory. An entry is marked
// Requested when a configured target would run that exact version.
func loadLocalPlugins() ([]*PluginPkg, error) {
	binPath := config.GetBinariesPath()
	m, err := manifest.Load(binPath)
	if err != nil {
		return nil, fmt.Errorf("loading plugin manifest: %w", err)
	}
	requested := make(map[string]bool)
	for serviceName := range config.GetServices() {
		name := config.GetServicePlugin(serviceName)
		version := config.GetServiceVersion(serviceName)
		if version == "" {
			if latest := m.Latest(name); latest != nil {
				version = latest.Version
			}
		}
		requested[name+"@"+version] = true
	}
	var plugins []*PluginPkg
	for _, entry := range m.Plugins {
		p := entry
		pkg := &PluginPkg{
			Name:      p.Name,
			Version:   p.Version,
			Path:      filepath.Join(binPath, p.BinaryPath),
			Installed: true,
			Requested: requested[p.Name+"@"+p.Version],
			entry:     &p,
		}
		pkg.queueCmd()
		plugins = append(plugins, pkg)
	}
	return plugins, nil
}

// resolvedVersion returns the installed version from p.entry when available,
// falling back to p.Version. Using this for inventory deduplication and display
// avoids mutating an unpinned request's public Version ("").
func resolvedVersion(p *PluginPkg) string {
	if p.entry != nil && p.entry.Version != "" {
		return p.entry.Version
	}
	return p.Version
}

// GetPlugins returns a combined list of all plugins (requested and local).
// Used by Run to determine which plugins to execute.
//
// Requested plugins already carry their resolved binary path and Installed state
// from NewPluginPkg (which consults the manifest by name+version), so they are
// taken as-is. Additional installed versions not already represented in the
// requested set (matched by name+resolvedVersion) are then appended for
// visibility in `list`.
func GetPlugins() []*PluginPkg {
	return mergePluginLists(getRequestedPlugins(), getLocalPlugins())
}

func mergePluginLists(requested, local []*PluginPkg) []*PluginPkg {
	output := append(make([]*PluginPkg, 0, len(requested)+len(local)), requested...)
	seen := make(map[string]bool, len(output))
	for _, plugin := range output {
		seen[plugin.Name+"@"+resolvedVersion(plugin)] = true
	}
	for _, plugin := range local {
		key := plugin.Name + "@" + resolvedVersion(plugin)
		if !seen[key] {
			seen[key] = true
			output = append(output, plugin)
		}
	}
	return output
}

// fetchInstallablePlugins lists plugins published to grc.store (the hub's
// anonymous /v1/plugins directory), keyed by their <namespace>/<plugin_id>
// coordinate. This replaced the vetted-list endpoint: it is DISCOVERY, not
// curation — install-time trust is the §6 signature verification, not presence
// in this list.
func fetchInstallablePlugins(ctx context.Context) ([]*PluginPkg, error) {
	items, err := oci.NewClient().Browse(ctx)
	if err != nil {
		return nil, fmt.Errorf("browsing grc.store plugins: %w", err)
	}
	var out []*PluginPkg
	for _, it := range items {
		if name := strings.TrimSpace(it.Coordinate()); name != "/" && name != "" {
			out = append(out, &PluginPkg{Name: name})
		}
	}
	return out, nil
}

// appendRemotePlugins appends grc.store-installable plugins not already in the slice.
func appendRemotePlugins(ctx context.Context, plugins []*PluginPkg) []*PluginPkg {
	remote, err := fetchInstallablePlugins(ctx)
	if err != nil {
		log.Printf("Warning: could not fetch remote plugin list: %v", err)
		return plugins
	}
	for _, vp := range remote {
		if !Contains(plugins, vp.Name) {
			plugins = append(plugins, &PluginPkg{Name: vp.Name, Installable: true})
		}
	}
	return plugins
}

// findPlugin returns the first plugin matching by name, or nil.
func findPlugin(slice []*PluginPkg, search string) *PluginPkg {
	for _, plugin := range slice {
		if plugin.Name == search {
			return plugin
		}
	}
	return nil
}

// Contains checks if a plugin with the given name exists in the slice.
func Contains(slice []*PluginPkg, search string) bool {
	return findPlugin(slice, search) != nil
}
