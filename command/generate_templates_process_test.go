package command

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/client"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"
)

const (
	generatorWorkerEnabled = "PRIVATEER_TEST_GENERATOR_WORKER"
	generatorWorkerRepo    = "PRIVATEER_TEST_GENERATOR_REPO"
	generatorWorkerSource  = "PRIVATEER_TEST_GENERATOR_SOURCE"
	generatorWorkerOutput  = "PRIVATEER_TEST_GENERATOR_OUTPUT"
	generatorWorkerLocal   = "PRIVATEER_TEST_GENERATOR_LOCAL"
	generatorWorkerService = "PRIVATEER_TEST_GENERATOR_SERVICE"
	generatorWorkerGoError = "PRIVATEER_TEST_GENERATOR_GO_ERROR"
	generatorTestTimeout   = 20 * time.Second
)

// The worker exercises the public entry point, including the real go-git
// clone, with an in-process Git server backed by a local fixture. It cannot
// contact the network to clone templates.
func TestGeneratorTemplatesWorker(t *testing.T) {
	if os.Getenv(generatorWorkerEnabled) == "" {
		return
	}
	const origin = "https://github.com/privateerproj/plugin-generator-templates.git"
	loader := server.MapLoader{}
	if path := os.Getenv(generatorWorkerRepo); path != "" {
		repo, err := git.PlainOpen(path)
		if err != nil {
			t.Fatal(err)
		}
		ep, err := transport.NewEndpoint(origin)
		if err != nil {
			t.Fatal(err)
		}
		loader[ep.String()] = repo.Storer
	}
	client.InstallProtocol("https", server.NewClient(loader))

	viper.Reset()
	viper.Set("source-path", os.Getenv(generatorWorkerSource))
	viper.Set("output-dir", os.Getenv(generatorWorkerOutput))
	viper.Set("local-templates", os.Getenv(generatorWorkerLocal))
	viper.Set("service-name", os.Getenv(generatorWorkerService))
	viper.Set("organization", "test-org")
	if os.Getenv(generatorWorkerGoError) != "" {
		execCommand = func(_ string, _ string, _ ...string) error {
			return errors.New("fixture dependency update failed")
		}
	}
	logger := hclog.New(&hclog.LoggerOptions{Output: os.Stderr, Level: hclog.Trace})
	os.Exit(GeneratePlugin(logger))
}

type generatorTemplateRun struct {
	temp, repo, source, output, local, service string
	failDependencyUpdate                       bool
}

type generatorTemplateProcess struct {
	output bytes.Buffer
	done   chan struct{}
	err    error
}

func startGeneratorTemplateRun(t *testing.T, run generatorTemplateRun) *generatorTemplateProcess {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), generatorTestTimeout)
	exe, err := os.Executable()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestGeneratorTemplatesWorker$")
	cmd.Env = append(os.Environ(),
		generatorWorkerEnabled+"=1", generatorWorkerRepo+"="+run.repo,
		generatorWorkerSource+"="+run.source, generatorWorkerOutput+"="+run.output,
		generatorWorkerLocal+"="+run.local, generatorWorkerService+"="+run.service,
		"TMPDIR="+run.temp, "TMP="+run.temp, "TEMP="+run.temp, "GORACE=atexit_sleep_ms=0")
	if run.failDependencyUpdate {
		cmd.Env = append(cmd.Env, generatorWorkerGoError+"=1")
	} else {
		cmd.Env = append(cmd.Env, generatorWorkerGoError+"=")
	}
	p := &generatorTemplateProcess{done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = &p.output, &p.output
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-p.done
	})
	return p
}

func (p *generatorTemplateProcess) requireExit(t *testing.T, expected int, message string) {
	t.Helper()
	<-p.done
	code := TestPass
	if p.err != nil {
		var err *exec.ExitError
		if !errors.As(p.err, &err) {
			t.Fatalf("generator process: %v\n%s", p.err, p.output.String())
		}
		code = err.ExitCode()
	}
	if expected != code || !strings.Contains(p.output.String(), message) {
		t.Fatalf("exit = %d, want %d and %q in output:\n%s", code, expected, message, p.output.String())
	}
}

func writeGeneratorFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newGeneratorTemplateRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range files {
		writeGeneratorFixture(t, filepath.Join(dir, name), contents)
		if _, err := tree.Add(name); err != nil {
			t.Fatal(err)
		}
	}
	author := &object.Signature{Name: "Fixture", Email: "fixture@example.test", When: time.Unix(1, 0)}
	if _, err := tree.Commit("fixture templates", &git.CommitOptions{Author: author, Committer: author}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func requireGeneratorFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, want) {
		t.Errorf("entries in %s = %v, want %v", dir, names, want)
	}
}

func requireGeneratorContents(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Errorf("%s = %q (%v), want %q", path, data, err, want)
	}
}

func requireNoGeneratedScaffold(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("output directory %s exists or could not be checked: %v", path, err)
	}
}

func gatedGeneratorCatalog(t *testing.T, source string) (*httptest.Server, <-chan struct{}, func()) {
	t.Helper()
	catalog, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	requested, release := make(chan struct{}), make(chan struct{})
	var requestedOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedOnce.Do(func() { close(requested) })
		select {
		case <-release:
			_, _ = w.Write(catalog)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		unblock()
		srv.Close()
	})
	return srv, requested, unblock
}

func waitForGeneratorCatalog(t *testing.T, p *generatorTemplateProcess, requested <-chan struct{}) {
	t.Helper()
	select {
	case <-requested:
	case <-p.done:
		t.Fatalf("generator exited before requesting its catalog: %v\n%s", p.err, p.output.String())
	case <-time.After(generatorTestTimeout):
		t.Fatal("generator did not request its catalog")
	}
}

func TestGeneratorOverlappingTemplateClones(t *testing.T) {
	sharedTmp := t.TempDir()
	legacy := filepath.Join(sharedTmp, "privateer-templates")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(legacy, "saved")
	writeGeneratorFixture(t, sentinel, "keep this directory")
	source := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	firstRepo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "first checkout for {{.ServiceName}}"})
	secondRepo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "second checkout for {{.ServiceName}}"})

	// By the time the first command requests its catalog, it has cloned its
	// templates but cannot have rendered them. Finish another command
	// before letting the first continue.
	catalogServer, requested, unblock := gatedGeneratorCatalog(t, source)
	firstOut := filepath.Join(t.TempDir(), "first")
	first := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: sharedTmp, repo: firstRepo, source: catalogServer.URL + "/catalog.yaml",
		output: firstOut, service: "alpha",
	})
	waitForGeneratorCatalog(t, first, requested)
	secondOut := filepath.Join(t.TempDir(), "second")
	second := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: sharedTmp, repo: secondRepo, source: source, output: secondOut, service: "beta",
	})
	second.requireExit(t, TestPass, "")
	requireGeneratorContents(t, filepath.Join(secondOut, "result.txt"), "second checkout for beta")
	requireGeneratorCheckoutStillInUse(t, sharedTmp)

	// A clone that fails while the first command is still waiting must also
	// leave that checkout alone and remove any scratch directory of its own.
	failedOut := filepath.Join(t.TempDir(), "failed")
	failed := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: sharedTmp, source: source, output: failedOut, service: "gamma",
	})
	failed.requireExit(t, InternalError, "error setting up templates directory")
	requireNoGeneratedScaffold(t, failedOut)
	requireGeneratorCheckoutStillInUse(t, sharedTmp)

	unblock()
	first.requireExit(t, TestPass, "")
	requireGeneratorContents(t, filepath.Join(firstOut, "result.txt"), "first checkout for alpha")
	requireGeneratorContents(t, sentinel, "keep this directory")
	requireGeneratorFiles(t, sharedTmp, "privateer-templates")
}

func requireGeneratorCheckoutStillInUse(t *testing.T, temp string) {
	t.Helper()
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	var checkouts []os.DirEntry
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "privateer-templates-") {
			checkouts = append(checkouts, entry)
		}
	}
	if len(checkouts) != 1 || !checkouts[0].IsDir() {
		t.Errorf("expected only the first command's checkout while it runs: %v", entries)
		return
	}
	checkout := filepath.Join(temp, checkouts[0].Name())
	requireGeneratorContents(t, filepath.Join(checkout, "result.txt.tmpl"), "first checkout for {{.ServiceName}}")
	if runtime.GOOS != "windows" {
		info, err := checkouts[0].Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Errorf("checkout permissions = %o, want no group or other access", info.Mode().Perm())
		}
	}
}

func TestGeneratorTemplateCheckoutLifecycle(t *testing.T) {
	validSource := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	missingSource := filepath.Join(t.TempDir(), "missing.yaml")
	validRepo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "hello {{.ServiceName}}"})
	brokenTemplate := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "{{"})
	brokenGo := newGeneratorTemplateRepo(t, map[string]string{"main.go.tmpl": "package {{.ServiceName}}\nfunc broken("})
	dependencyRepo := newGeneratorTemplateRepo(t, map[string]string{
		"go.mod":          "module example.test/generated\n",
		"result.txt.tmpl": "generated for {{.ServiceName}}",
	})
	for _, tc := range []struct {
		name             string
		source           string
		repo             string
		service          string
		blockDestination bool
		failDependency   bool
		code             int
		diagnostic       string
		wantFile         string
	}{
		{
			name: "success", source: validSource, repo: validRepo, service: "worker",
			code: TestPass, wantFile: "hello worker",
		},
		{
			name: "missing required flag", source: validSource, repo: validRepo,
			code: BadUsage, diagnostic: "required: --service-name",
		},
		{
			name: "clone fails", source: validSource, service: "worker",
			code: InternalError, diagnostic: "error setting up templates directory",
		},
		{
			name: "catalog is missing", source: missingSource, repo: validRepo, service: "worker",
			code: InternalError, diagnostic: "missing.yaml",
		},
		{
			name: "template does not parse", source: validSource, repo: brokenTemplate, service: "worker",
			code: TestFail, diagnostic: "parsing template",
		},
		{
			name: "generated Go does not parse", source: validSource, repo: brokenGo, service: "worker",
			code: TestFail, diagnostic: "is not valid Go",
		},
		{
			name: "destination is blocked", source: validSource, repo: validRepo, service: "worker",
			blockDestination: true, code: InternalError, diagnostic: "must be a directory",
		},
		{
			name: "dependency update fails", source: validSource, repo: dependencyRepo, service: "worker",
			failDependency: true, code: InternalError, diagnostic: "fixture dependency update failed",
			wantFile: "generated for worker",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			// A sibling unrelated to the generator must survive both successful
			// runs and errors. Only the current checkout should be cleaned up.
			marker := filepath.Join(temp, "unrelated")
			writeGeneratorFixture(t, marker, "keep")
			out := filepath.Join(t.TempDir(), "output")
			if tc.blockDestination {
				writeGeneratorFixture(t, out, "previous data")
			}
			p := startGeneratorTemplateRun(t, generatorTemplateRun{
				temp: temp, repo: tc.repo, source: tc.source, output: out,
				service: tc.service, failDependencyUpdate: tc.failDependency,
			})
			p.requireExit(t, tc.code, tc.diagnostic)
			requireGeneratorFiles(t, temp, "unrelated")
			requireGeneratorContents(t, marker, "keep")
			switch {
			case tc.wantFile != "":
				requireGeneratorContents(t, filepath.Join(out, "result.txt"), tc.wantFile)
			case tc.blockDestination:
				requireGeneratorContents(t, out, "previous data")
			default:
				requireNoGeneratedScaffold(t, out)
			}
			if tc.code == BadUsage && strings.Contains(p.output.String(), "Cloning templates repo") {
				t.Error("generator attempted to clone before validating flags")
			}
		})
	}
}

func TestGeneratorDoesNotOwnLocalTemplates(t *testing.T) {
	source := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	for _, tc := range []struct {
		name, template, message string
		code                    int
	}{
		{name: "success", template: "local {{.ServiceName}}", code: TestPass},
		{name: "render failure", template: "{{", message: "parsing template", code: TestFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := t.TempDir()
			templatePath := filepath.Join(local, "result.txt.tmpl")
			writeGeneratorFixture(t, templatePath, tc.template)
			temp := filepath.Join(t.TempDir(), "unusable-temp")
			writeGeneratorFixture(t, temp, "not a directory")
			out := filepath.Join(t.TempDir(), "generated")
			p := startGeneratorTemplateRun(t, generatorTemplateRun{
				temp: temp, source: source, local: local, output: out, service: "worker",
			})
			p.requireExit(t, tc.code, tc.message)
			requireGeneratorContents(t, templatePath, tc.template)
			requireGeneratorFiles(t, local, "result.txt.tmpl")
			requireGeneratorContents(t, temp, "not a directory")
			if strings.Contains(p.output.String(), "Cloning templates repo") {
				t.Error("generator attempted to clone with --local-templates")
			}
			if tc.code == TestPass {
				requireGeneratorContents(t, filepath.Join(out, "result.txt"), "local worker")
			} else {
				requireNoGeneratedScaffold(t, out)
			}
		})
	}
}

func TestGeneratorReportsAnUnusableTemporaryDirectory(t *testing.T) {
	source := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	repo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "hello"})
	temp := filepath.Join(t.TempDir(), "unusable-temp")
	writeGeneratorFixture(t, temp, "not a directory")
	out := filepath.Join(t.TempDir(), "generated")
	p := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: temp, repo: repo, source: source, output: out, service: "worker",
	})
	p.requireExit(t, InternalError, "creating temporary templates directory")
	if strings.Contains(p.output.String(), "Cloning templates repo") {
		t.Error("generator attempted to clone without a temporary directory")
	}
	requireNoGeneratedScaffold(t, out)
	requireGeneratorContents(t, temp, "not a directory")
}

func TestGeneratorMayWriteToTheFormerSharedCheckoutPath(t *testing.T) {
	temp := t.TempDir()
	out := filepath.Join(temp, "privateer-templates")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(out, "previous.txt")
	writeGeneratorFixture(t, sentinel, "existing project file")
	repo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "hello {{.ServiceName}}"})
	source := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	p := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: temp, repo: repo, source: source, output: out, service: "worker",
	})
	p.requireExit(t, TestPass, "")
	requireGeneratorContents(t, sentinel, "existing project file")
	requireGeneratorContents(t, filepath.Join(out, "result.txt"), "hello worker")
	requireGeneratorFiles(t, out, "data", "previous.txt", "result.txt")
	requireGeneratorFiles(t, temp, "privateer-templates")
}

func TestGeneratorReportsCheckoutCleanupFailureWithoutLosingOutput(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("requires Unix directory write permissions")
	}
	temp := t.TempDir()
	repo := newGeneratorTemplateRepo(t, map[string]string{"result.txt.tmpl": "hello {{.ServiceName}}"})
	source := writeTestCatalog(t, t.TempDir(), "catalog.yaml", "TEST")
	catalogServer, requested, unblock := gatedGeneratorCatalog(t, source)
	out := filepath.Join(t.TempDir(), "generated")
	p := startGeneratorTemplateRun(t, generatorTemplateRun{
		temp: temp, repo: repo, source: catalogServer.URL + "/catalog.yaml",
		output: out, service: "worker",
	})
	waitForGeneratorCatalog(t, p, requested)
	dirs, err := os.ReadDir(temp)
	if err != nil || len(dirs) != 1 || !dirs[0].IsDir() {
		t.Fatalf("expected exactly one owned checkout: %v (%v)", dirs, err)
	}
	checkout := filepath.Join(temp, dirs[0].Name())
	gitDir := filepath.Join(checkout, ".git")
	// The scaffold walker skips .git. Preventing deletes there permits
	// rendering and publication to complete, but makes checkout removal fail.
	if err := os.Chmod(gitDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gitDir, 0o700) })
	unblock()
	p.requireExit(t, TestPass, "could not remove temporary templates directory")
	if !strings.Contains(p.output.String(), checkout) {
		t.Errorf("cleanup warning does not name %s:\n%s", checkout, p.output.String())
	}
	requireGeneratorContents(t, filepath.Join(out, "result.txt"), "hello worker")
}
