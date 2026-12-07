package localrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homelab-0/agent-flow-kit/internal/localmodels"
)

const digest = "vllm/vllm-openai:v0.30.0@sha256:0a51ea5b4ae2aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func recipe(t *testing.T, launch string) localmodels.Recipe {
	t.Helper()
	var r localmodels.Recipe
	if err := json.Unmarshal([]byte(`{"card":"rtx-5090-32gb","engine":"vllm","launch":`+launch+`}`), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPlanRefuses(t *testing.T) {
	for _, c := range []struct{ launch, want string }{
		{`{"kind":"host","backend":"nvidia"}`, "runs on the machine itself"},
		{`{"backend":"nvidia","image":"vllm/vllm-openai:latest","port":8000}`, "isn't pinned by digest"},
		{`{"backend":"amd-rocm","image":"` + digest + `","port":8000}`, "for amd-rocm"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"machines":2}`, "spans 2 machines"},
		{`{"backend":"nvidia","image":null,"build":{"repo":"x"},"port":8000}`, "builds its image"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["--privileged"]}`, `"--privileged"`},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["-v /etc:/etc"]}`, "a folder AFK doesn't know"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["--cap-add SYS_ADMIN"]}`, "a privilege AFK doesn't give"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"env":{"NCCL_IB_HCA":"${IB}"}}`, "isn't a plain value"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"env":{"bad-name":"1"}}`, "odd name"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"prepare":["make"]}`, "preparation steps"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"config":{"at":"/x","sha256":"00","text":"hi"}}`, "doesn't match its sha256"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"weights":{"repo":"o/m","revision":"abc","at":"../x"}}`, "odd place"},
		{`{"backend":"nvidia","image":"` + digest + `"}`, "names no port"},
		{`{"backend":"nvidia","image":"dir:/tmp/x@sha256:` + strings.Repeat("a", 64) + `","port":8000}`, "isn't pinned by digest"},
		{`{"backend":"nvidia","image":"oci-archive:/tmp/x.tar@sha256:` + strings.Repeat("a", 64) + `","port":8000}`, "isn't pinned by digest"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["--gpus device=1"]}`, "passes the GPU itself"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["--cap-drop=ALL --privileged"]}`, "doesn't run"},
		{`{"backend":"nvidia","image":"` + digest + `","port":8000,"flags":["--network none"]}`, "doesn't run"},
		{`{"backend":"nvidia","image":"localhost:5000/x@sha256:` + strings.Repeat("a", 64) + `","port":8000}`, "registry on this machine"},
	} {
		if _, err := Plan("r", recipe(t, c.launch), "/hub"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.launch, err, c.want)
		}
	}
}

func TestPlanKeepsKnownFlags(t *testing.T) {
	h := sha256.Sum256([]byte("patch"))
	s, err := Plan("nvidia/rtx-5090-32gb/m.vllm.64k", recipe(t, `{"backend":"nvidia","cards":1,"image":"`+digest+`","port":8000,"shm":"16g",
		"entrypoint":"vllm","args":["serve","/models/m","--served-model-name","m-afk","--host","0.0.0.0"],
		"env":{"HF_HUB_OFFLINE":"1","HF_TOKEN":"${HF_TOKEN:-}"},
		"flags":["--ipc host","--network host","--ulimit memlock=-1","--ulimit stack=67108864","--cap-add=IPC_LOCK","--gpus all","-v ${HF_HOME}:/root/.cache/huggingface","--security-opt no-new-privileges","--cap-drop ALL"],
		"config":{"at":"/tmp/p.diff","sha256":"`+hex.EncodeToString(h[:])+`","text":"patch"},
		"weights":[{"repo":"o/m","revision":"0123456789abcdef0123456789abcdef01234567","at":"/models/m","layout":"dir"},{"repo":"o/d","revision":"abcdef","at":"/root/.cache/huggingface","layout":"hub"}]}`), "/home/u/.cache/huggingface/hub")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Name, "afk-nvidia-rtx-5090-32gb-m.vllm.64k-") || s.Served != "m-afk" || !s.GPU || s.Shm != "16g" {
		t.Errorf("%+v", s)
	}
	want := []string{"--ulimit=memlock=-1", "--ulimit=stack=67108864", "--cap-add=IPC_LOCK", "--security-opt=no-new-privileges", "--cap-drop=ALL"}
	if !slices.Equal(s.Flags, want) {
		t.Errorf("flags %q", s.Flags)
	}
	if len(s.Dropped) != 3 || !strings.Contains(s.Dropped[0], "--ipc host") || !strings.Contains(s.Dropped[1], "--network host") {
		t.Errorf("dropped %q", s.Dropped)
	}
	if !slices.Equal(s.TokenEnv, []string{"HF_TOKEN"}) || s.Env["HF_TOKEN"] != "" || s.Env["HF_HUB_OFFLINE"] != "1" {
		t.Errorf("env %v token %v", s.Env, s.TokenEnv)
	}
	if len(s.Mounts) != 2 || s.Mounts[1] != (Mount{Host: "/home/u/.cache/huggingface/hub/models--o--d", At: "/root/.cache/huggingface/hub/models--o--d", RO: true}) {
		t.Errorf("mounts %+v", s.Mounts)
	}
	if len(s.Files) != 1 || s.Files[0].At != "/tmp/p.diff" {
		t.Errorf("files %+v", s.Files)
	}
}

func TestArgvMountsSnapshotFilesAndGPU(t *testing.T) {
	// The mounts name the blob's real path (macOS's temp folder is a
	// link into /private).
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blobs := filepath.Join(dir, "blobs")
	snap := filepath.Join(dir, "snapshots", "rev")
	if err := os.MkdirAll(filepath.Join(snap, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(blobs, 0o755)
	for _, f := range []string{"config.json", "sub/model.safetensors"} {
		blob := filepath.Join(blobs, strings.ReplaceAll(f, "/", "_"))
		if err := os.WriteFile(blob, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(blob, filepath.Join(snap, f)); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"entrypoint":["python3","-m"],"args":["vllm"],
		"weights":{"repo":"o/m","revision":"rev","at":"/models/m","layout":"dir"}}`), "/hub")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(repo, rev string) string { return snap }
	a, err := s.Argv(Runtime{Name: "docker", Path: "docker"}, 18000, snapshot, "/files")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(a, " ")
	for _, w := range []string{
		"--publish 127.0.0.1:18000:8000", "--gpus all",
		"--volume " + filepath.Join(blobs, "config.json") + ":/models/m/config.json:ro",
		"--volume " + filepath.Join(blobs, "sub_model.safetensors") + ":/models/m/sub/model.safetensors:ro",
		"--entrypoint python3 " + digest + " -m vllm",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %s", w, got)
		}
	}
	a, _ = s.Argv(Runtime{Name: "podman", Path: "podman"}, 18000, snapshot, "/files")
	if got := strings.Join(a, " "); !strings.Contains(got, "--device nvidia.com/gpu=all") || strings.Contains(got, "--gpus") {
		t.Errorf("podman: %s", got)
	}
	if _, err := s.Argv(Runtime{Name: "docker"}, 1, func(string, string) string { return filepath.Join(dir, "none") }, "/f"); err == nil || !strings.Contains(err.Error(), "afk local pull m") {
		t.Errorf("unpulled: %v", err)
	}
}

func TestFindRuntime(t *testing.T) {
	look := func(have ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			if slices.Contains(have, n) {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("no")
		}
	}
	dockerDown := Runner{Out: func(_ context.Context, bin string, args ...string) ([]byte, error) {
		if strings.HasSuffix(bin, "docker") {
			return nil, errors.New("Cannot connect to the Docker daemon")
		}
		return []byte("5.4.0"), nil
	}}
	rt, err := FindRuntime(context.Background(), dockerDown, "", look("docker", "podman"))
	if err != nil || rt.Name != "podman" {
		t.Errorf("%+v %v", rt, err)
	}
	if _, err := FindRuntime(context.Background(), dockerDown, "docker", look("docker", "podman")); err == nil || !strings.Contains(err.Error(), "doesn't answer") {
		t.Errorf("%v", err)
	}
	if _, err := FindRuntime(context.Background(), dockerDown, "", look()); err == nil || !strings.Contains(err.Error(), "isn't installed") {
		t.Errorf("%v", err)
	}
}

func TestRecordsAndReady(t *testing.T) {
	state := t.TempDir()
	r := Record{Recipe: "m", Name: "afk-m", Port: 18000, StartedAt: time.Now()}
	if err := Save(state, r); err != nil {
		t.Fatal(err)
	}
	if rs := Records(state); len(rs) != 1 || rs[0].URL() != "http://127.0.0.1:18000" {
		t.Errorf("%+v", rs)
	}
	_ = Forget(state, "afk-m")
	if len(Records(state)) != 0 {
		t.Error("forgot nothing")
	}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n++; n < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Ready(ctx, srv.Client(), srv.URL, func() (bool, string) { return true, "running" }, nil); err != nil {
		t.Error(err)
	}
	if err := Ready(ctx, srv.Client(), "http://127.0.0.1:1", func() (bool, string) { return false, "exited" }, nil); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Errorf("%v", err)
	}
}

func TestContainerNamesDontCollide(t *testing.T) {
	if a, b := ContainerName("A/b"), ContainerName("a-b"); a == b {
		t.Errorf("%s == %s", a, b)
	}
	if n := ContainerName(strings.Repeat("x", 200)); len(n) > 64 {
		t.Errorf("%d: %s", len(n), n)
	}
	if !digestRE.MatchString("localhost:5000/vllm/vllm-openai:v1@sha256:" + strings.Repeat("a", 64)) {
		t.Error("a registry with a port should pass")
	}
}

func TestArgvRefusesLinksOutOfTheCache(t *testing.T) {
	dir := t.TempDir()
	snap := filepath.Join(dir, "models--o--m", "snapshots", "rev")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	if err := os.Symlink(outside, filepath.Join(snap, "config.json")); err != nil {
		t.Fatal(err)
	}
	s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"weights":{"repo":"o/m","revision":"rev","at":"/models/m","layout":"dir"}}`), "/hub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Argv(Runtime{Name: "docker"}, 1, func(string, string) string { return snap }, "/f"); err == nil || !strings.Contains(err.Error(), "outside its cache folder") {
		t.Errorf("%v", err)
	}
}

// nvidia-smi gives some processes as whole command lines, commas and
// all: only the program's name is kept.
func TestGPUUsersNames(t *testing.T) {
	r := Runner{Out: func(context.Context, string, ...string) ([]byte, error) {
		return []byte("1234, /usr/lib/chromium/chromium --type=gpu-process --flags=a,b,c, 312\n5678, /usr/bin/ollama, 6000\nbad line\n"), nil
	}}
	us := GPUUsers(context.Background(), r, func(string) (string, error) { return "/usr/bin/nvidia-smi", nil })
	if len(us) != 2 || us[0].Name != "chromium" || us[0].MiB != 312 || us[1].Name != "ollama" || us[1].PID != 5678 {
		t.Errorf("%+v", us)
	}
}

// A recipe can't point the container daemon at this machine's network.
func TestPlanRefusesLocalRegistry(t *testing.T) {
	for _, img := range []string{"localhost:5000/x", "127.0.0.1:8080/x", "169.254.169.254/x", "10.0.0.5/x", "[::1]:5000/x", "reg.internal/x"} {
		if !localRegistry(img + "@sha256:" + strings.Repeat("a", 64)) {
			t.Errorf("%s passed", img)
		}
	}
	for _, img := range []string{"vllm/vllm-openai", "ghcr.io/o/x", "nvcr.io/nvidia/x", "lmsysorg/sglang:v1"} {
		if localRegistry(img + "@sha256:" + strings.Repeat("a", 64)) {
			t.Errorf("%s refused", img)
		}
	}
}

func TestClaimIsExclusive(t *testing.T) {
	state := t.TempDir()
	release, err := Claim(state, "afk-x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Claim(state, "afk-x"); !errors.Is(err, ErrBusy) {
		t.Errorf("second claim: %v", err)
	}
	release()
	r2, err := Claim(state, "afk-x")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	r2()
}

func TestArgvRefusesTwoSourcesForOnePlace(t *testing.T) {
	s := Spec{Name: "afk-x", Image: "i", Port: 1, Mounts: []Mount{{Host: "/a", At: "/m", RO: true}, {Host: "/a", At: "/m", RO: true}}}
	a, err := s.Argv(Runtime{Name: "docker", Path: "docker"}, 1, nil, t.TempDir())
	if err != nil || strings.Count(strings.Join(a, " "), "/a:/m:ro") != 1 {
		t.Errorf("same mount twice: %v %v", a, err)
	}
	s.Mounts[1].Host = "/b"
	if _, err := s.Argv(Runtime{Name: "docker", Path: "docker"}, 1, nil, t.TempDir()); err == nil {
		t.Error("two sources for one place passed")
	}
}

func TestLocalEndpoint(t *testing.T) {
	for _, h := range []string{"", "unix:///run/user/1000/docker.sock", "npipe:////./pipe/docker_engine", "tcp://localhost:2375", "tcp://127.0.0.1:2375", "ssh://core@127.0.0.1:52000/run/podman/podman.sock", "tcp://[::1]:2375"} {
		if !LocalEndpoint(h) {
			t.Errorf("%q counted as remote", h)
		}
	}
	for _, h := range []string{"tcp://docker:2375", "ssh://me@gpu-box", "tcp://10.0.0.5:2376"} {
		if LocalEndpoint(h) {
			t.Errorf("%q counted as local", h)
		}
	}
}

func TestStatusesCapsWorkers(t *testing.T) {
	var mu sync.Mutex
	now, peak := 0, 0
	run := Runner{Out: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
		mu.Lock()
		now++
		peak = max(peak, now)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
		return []byte("running\n"), nil
	}}
	recs := make([]Record, 12)
	for i := range recs {
		recs[i].Name = fmt.Sprintf("afk-%d", i)
	}
	Statuses(context.Background(), run, recs)
	if peak > statusWorkers {
		t.Fatalf("peak %d inspections at once, want at most %d", peak, statusWorkers)
	}
	for _, r := range recs {
		if r.Status != "running" {
			t.Fatalf("%s status %q", r.Name, r.Status)
		}
	}
}

func TestRemotePodmanConnection(t *testing.T) {
	t.Setenv("CONTAINER_HOST", "")
	t.Setenv("CONTAINER_CONNECTION", "")
	fake := func(remote, list string) Runner {
		return Runner{Out: func(ctx context.Context, bin string, args ...string) ([]byte, error) {
			switch args[0] {
			case "info":
				return []byte(remote + "\n"), nil
			case "system":
				if list == "" {
					return nil, errors.New("no connections")
				}
				return []byte(list), nil
			}
			return nil, errors.New("unexpected")
		}}
	}
	ctx := context.Background()
	if got := remoteEndpoint(ctx, fake("false", ""), "podman", "podman"); got != "" {
		t.Fatalf("local podman: %q", got)
	}
	machine := "podman-machine-default\tssh://core@127.0.0.1:52000/run/user/1000/podman/podman.sock\ttrue\n"
	if got := remoteEndpoint(ctx, fake("true", machine), "podman", "podman"); got != "" {
		t.Fatalf("podman machine counted as remote: %q", got)
	}
	far := "podman-machine-default\tssh://core@127.0.0.1:52000/run/podman.sock\tfalse\ngpu-box\tssh://me@gpu-box/run/podman.sock\ttrue\n"
	if got := remoteEndpoint(ctx, fake("true", far), "podman", "podman"); got != "ssh://me@gpu-box/run/podman.sock" {
		t.Fatalf("remote default: %q", got)
	}
	t.Setenv("CONTAINER_CONNECTION", "podman-machine-default")
	if got := remoteEndpoint(ctx, fake("true", far), "podman", "podman"); got != "" {
		t.Fatalf("CONTAINER_CONNECTION to the machine: %q", got)
	}
	t.Setenv("CONTAINER_CONNECTION", "")
	if got := remoteEndpoint(ctx, fake("true", ""), "podman", "podman"); got == "" {
		t.Fatal("remote podman with no readable connection was accepted")
	}
}

func TestVLLMVersion(t *testing.T) {
	if v, ok := VLLMVersion(digest); !ok || v != "0.30.0" {
		t.Errorf("%q %v", v, ok)
	}
	for _, img := range []string{
		"vllm/vllm-openai:latest@sha256:" + strings.Repeat("a", 64),
		"vllm/vllm-openai:v0.30.0",
		"ghcr.io/x/vllm-openai:v0.30.0@sha256:" + strings.Repeat("a", 64),
		"lmsysorg/sglang:v0.5@sha256:" + strings.Repeat("a", 64),
	} {
		if _, ok := VLLMVersion(img); ok {
			t.Errorf("%s read as a vLLM release", img)
		}
	}
}

func TestNativePlanMapsPaths(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	hub := filepath.Join(dir, "hf", "hub")
	repoDir := filepath.Join(dir, "repo")
	snap := filepath.Join(repoDir, "snapshots", "rev")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(repoDir, "blob")
	_ = os.WriteFile(blob, []byte("w"), 0o644)
	_ = os.Symlink(blob, filepath.Join(snap, "model.safetensors"))
	_ = os.MkdirAll(filepath.Join(hub, "models--o--d"), 0o755)
	h := sha256.Sum256([]byte("{}"))
	s, err := Plan("m", recipe(t, `{"backend":"nvidia","cards":1,"image":"`+digest+`","port":8000,"shm":"16g",
		"entrypoint":"vllm","args":["serve","/models/m","--served-model-name","m","--host","0.0.0.0","--port=8000","--chat-template","/cfg/t.jinja","--speculative-config","{\"model\": \"/models/m\"}","--trust-remote-code"],
		"env":{"VLLM_USE_V1":"1","HF_HUB_ENABLE_HF_TRANSFER":"0"},
		"config":{"at":"/cfg/t.jinja","sha256":"`+hex.EncodeToString(h[:])+`","text":"{}"},
		"weights":[{"repo":"o/m","revision":"rev","at":"/models/m","layout":"dir"},{"repo":"o/d","revision":"r2","at":"/root/.cache/huggingface","layout":"hub"}]}`), hub)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.NativeVersion(); err != nil || v != "0.30.0" {
		t.Fatalf("%q %v", v, err)
	}
	files := filepath.Join(dir, "files")
	p, err := s.NativePlanFor("/v/bin/vllm", 18000, hub, func(repo, rev string) string { return snap }, files)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(files, s.Name)
	view := func(at string) string { return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(at, "/"))) }
	want := []string{"/v/bin/vllm", "serve", view("/models/m"), "--served-model-name", "m",
		"--chat-template", view("/cfg/t.jinja"), "--speculative-config", `{"model": "` + view("/models/m") + `"}`, "--trust-remote-code",
		"--host", "127.0.0.1", "--port", "18000"}
	if !slices.Equal(p.Argv, want) {
		t.Errorf("argv\n%q\nwant\n%q", p.Argv, want)
	}
	for _, e := range []string{"HF_HUB_CACHE=" + view("/root/.cache/huggingface/hub"), "HF_HUB_OFFLINE=1", "VLLM_HOST_IP=127.0.0.1", "NCCL_SOCKET_IFNAME=lo", "VLLM_USE_V1=1"} {
		if !slices.Contains(p.Env, e) {
			t.Errorf("env %q lacks %s", p.Env, e)
		}
	}
	if len(p.Notes) != 2 {
		t.Errorf("notes %q", p.Notes)
	}
	if err := s.MakeView(p); err != nil {
		t.Fatal(err)
	}
	// The view holds what the container would see: the named files, the
	// one repo folder of the cache, the recipe's file.
	if b, err := os.ReadFile(filepath.Join(view("/models/m"), "model.safetensors")); err != nil || string(b) != "w" {
		t.Errorf("weights in the view: %q %v", b, err)
	}
	if es, _ := os.ReadDir(view("/root/.cache/huggingface/hub")); len(es) != 1 || es[0].Name() != "models--o--d" {
		t.Errorf("hub view %v", es)
	}
	if b, _ := os.ReadFile(view("/cfg/t.jinja")); string(b) != "{}" {
		t.Errorf("file %q", b)
	}
	// A recipe whose weights aren't here isn't started.
	if _, err := s.NativePlanFor("/v/bin/vllm", 18000, hub, func(repo, rev string) string { return filepath.Join(dir, "none") }, files); err == nil {
		t.Error("ran without its weights")
	}
}

func TestNativePlanRefuses(t *testing.T) {
	for args, why := range map[string]string{
		`"serve","/models/m","--allowed-local-media-path","/"`:                   "--allowed-local-media-path",
		`"serve","/models/m","--distributed-executor-backend","ray"`:             "Ray",
		`"serve","/models/m","--distributed-executor-backend=ray"`:               "Ray",
		`"serve","/models/m","--config","/models/m/c.yaml"`:                      "--config",
		`"serve","/models/m","--hos","0.0.0.0"`:                                  "short for --host",
		`"serve","/models/m","--chat-template","/vllm-workspace/t.jinja"`:        "/vllm-workspace/t.jinja",
		`"serve","/models/m","--uds","/tmp/s"`:                                   "--uds",
		`"serve","/models/m","--allowed_local_media_path","."`:                   "--allowed-local-media-path",
		`"serve","/models/m","--allowed-local-media","."`:                        "may be read as --allowed-local-media-path",
		`"serve","/models/m","--distributed_executor_backend=ray"`:               "Ray",
		`"serve","/models/m","--kv-transfer-config.kv_connector","X"`:            "--kv-transfer-config",
		`"serve","/models/m","--kv_events_config.enable_kv_cache_events","true"`: "--kv-events-config",
		`"serve","/models/m","-dpa","0.0.0.0"`:                                   "--data-parallel-address",
		`"serve","/models/m","-dpp","1234"`:                                      "--data-parallel-rpc-port",
		`"serve","/models/m","-dpb","ray"`:                                       "Ray",
		`"serve","/models/m","--nnodes","2"`:                                     "--nnodes",
		`"serve","/models/m","--master-addr","10.0.0.1"`:                         "--master-addr",
		`"serve","/models/m","--otlp-traces-endpoint","http://x"`:                "--otlp-traces-endpoint",
	} {
		s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"entrypoint":"vllm","args":[`+args+`],
			"weights":{"repo":"o/m","revision":"rev","at":"/models/m","layout":"dir"}}`), "/hub")
		if err != nil {
			t.Fatal(err)
		}
		snap := t.TempDir()
		_ = os.WriteFile(filepath.Join(snap, "f"), nil, 0o644)
		if _, err := s.NativePlanFor("/v/bin/vllm", 1, "/hub", func(string, string) string { return snap }, t.TempDir()); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", args, err)
		}
	}
	for env, why := range map[string]string{`"LD_PRELOAD":"x.so"`: "LD_PRELOAD", `"PYTHONPATH":"x"`: "PYTHONPATH", `"VLLM_ALLOW_RUNTIME_LORA_UPDATING":"1"`: "VLLM_ALLOW_RUNTIME_LORA_UPDATING", `"HF_HOME":"hf"`: "HF_HOME"} {
		s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"entrypoint":"vllm","args":["serve","o/m"],"env":{`+env+`}}`), "/hub")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.NativePlanFor("/v/bin/vllm", 1, "/hub", func(string, string) string { return "" }, t.TempDir()); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", env, err)
		}
	}
}

func TestNativePlanRefusesConfigAtRoot(t *testing.T) {
	for _, at := range []string{"/", "/cfg/"} {
		s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"entrypoint":"vllm","args":["serve","o/m","--chat-template","/home/u/.ssh/id"]}`), "/hub")
		if err != nil {
			t.Fatal(err)
		}
		s.Files = append(s.Files, File{At: at, Text: "x"})
		if _, err := s.NativePlanFor("/v/bin/vllm", 1, "/hub", func(string, string) string { return "" }, t.TempDir()); err == nil {
			t.Errorf("config at %s let a host path through", at)
		}
	}
}

func TestNativeVersionRefuses(t *testing.T) {
	s, err := Plan("m", recipe(t, `{"backend":"nvidia","image":"`+digest+`","port":8000,"entrypoint":["python3","-m"],"args":["vllm"]}`), "/hub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.NativeVersion(); err == nil {
		t.Error("a python -m entrypoint ran natively")
	}
	s, err = Plan("m", recipe(t, `{"backend":"nvidia","image":"lmsysorg/sglang:v1@sha256:`+strings.Repeat("b", 64)+`","port":8000,"entrypoint":"vllm","args":["serve"]}`), "/hub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.NativeVersion(); err == nil {
		t.Error("an sglang image ran natively")
	}
}

func TestReplacePath(t *testing.T) {
	for in, want := range map[string]string{
		"/models/m":           "/h",
		"/models/m/x":         "/h/x",
		"/models/mm":          "/models/mm",
		"a=/models/m":         "a=/h",
		"x/models/m":          "x/models/m",
		`{"p": "/models/m"}`:  `{"p": "/h"}`,
		"/models/m,/models/m": "/h,/h",
	} {
		if got := replacePath(in, "/models/m", "/h"); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestRewritePathsOnePass(t *testing.T) {
	host := map[string]string{"/models/m": "/tmp/cache/a", "/tmp": "/tmp/cache/b", "/home": "/x/home"}
	got := rewritePaths("/models/m /tmp/f a=/home/u,/models/mm", []string{"/models/m", "/tmp", "/home"}, func(k string) string { return host[k] })
	if want := "/tmp/cache/a /tmp/cache/b/f a=/x/home/u,/models/mm"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestNativePlanJoinsSetsAtOneFolder(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	hub := filepath.Join(dir, "hf", "hub")
	snaps := map[string]string{}
	for repo, file := range map[string]string{"o/a": "config.json", "o/b": "model.safetensors"} {
		repoDir := filepath.Join(dir, strings.ReplaceAll(repo, "/", "-"))
		snap := filepath.Join(repoDir, "snapshots", "rev")
		_ = os.MkdirAll(snap, 0o755)
		blob := filepath.Join(repoDir, "blob")
		_ = os.WriteFile(blob, []byte(repo), 0o644)
		_ = os.Symlink(blob, filepath.Join(snap, file))
		snaps[repo] = snap
	}
	s, err := Plan("m", recipe(t, `{"backend":"nvidia","cards":1,"image":"`+digest+`","port":8000,
		"entrypoint":"vllm","args":["serve","/models/m"],
		"weights":[{"repo":"o/a","revision":"rev","at":"/models/m","layout":"dir"},{"repo":"o/b","revision":"rev","at":"/models/m","layout":"dir"}]}`), hub)
	if err != nil {
		t.Fatal(err)
	}
	files := filepath.Join(dir, "files")
	p, err := s.NativePlanFor("/v/bin/vllm", 18000, hub, func(repo, rev string) string { return snaps[repo] }, files)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MakeView(p); err != nil {
		t.Fatal(err)
	}
	m := filepath.Join(files, s.Name, "models", "m")
	for f, want := range map[string]string{"config.json": "o/a", "model.safetensors": "o/b"} {
		if b, err := os.ReadFile(filepath.Join(m, f)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", f, b, err)
		}
	}
}

func TestTailFileReadsTheEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	big := strings.Repeat("x", 2<<20) + "\nlast one\nlast two\n"
	_ = os.WriteFile(p, []byte(big), 0o644)
	if got := tailFile(p, 2); got != "last one\nlast two" {
		t.Errorf("%q", got)
	}
}

func TestNativePlanRefusesOddPaths(t *testing.T) {
	for _, arg := range []string{`"/tmp/../models/m"`, `"x\n/etc/passwd"`} {
		s, err := Plan("m", recipe(t, `{"backend":"nvidia","cards":1,"image":"`+digest+`","port":8000,
			"entrypoint":"vllm","args":["serve",`+arg+`],
			"weights":[{"repo":"o/m","revision":"rev","at":"/models/m","layout":"hub"}]}`), t.TempDir())
		if err != nil {
			continue // refused by Plan already
		}
		if _, err := s.NativePlanFor("/v/bin/vllm", 18000, t.TempDir(), func(repo, rev string) string { return "" }, t.TempDir()); err == nil {
			t.Errorf("%s: not refused", arg)
		}
	}
	if got := rewritePaths("a\n/models/m", []string{"/models/m"}, func(string) string { return "/h" }); got != "a\n/h" {
		t.Errorf("after a newline: %q", got)
	}
}

func TestVLLMMemory(t *testing.T) {
	s := Spec{Image: "vllm/vllm-openai:v0.30.0@sha256:" + strings.Repeat("a", 64), Args: []string{"serve", "/m", "--gpu-memory-utilization=0.9", "-tp", "1"}}
	if share, n := s.VLLMMemory(); share != 0.9 || n != 1 {
		t.Fatalf("%v %v", share, n)
	}
	gs := []GPUMem{{Index: 0, TotalMiB: 32607, FreeMiB: 28800}}
	err := s.CheckVLLMMemory(gs, "")
	if err == nil || !strings.Contains(err.Error(), "--gpu-memory 0.85") {
		t.Fatalf("%v", err)
	}
	// Measured on a 32 GiB card: vLLM came up at 0.9 with 29544 MiB
	// free, and stopped with about 29350.
	if err := s.CheckVLLMMemory([]GPUMem{{TotalMiB: 32607, FreeMiB: 29544}}, ""); err != nil {
		t.Error(err)
	}
	if s.CheckVLLMMemory([]GPUMem{{TotalMiB: 32607, FreeMiB: 29350}}, "") == nil {
		t.Error("passed a start vLLM refused")
	}
	if s.CheckVLLMMemory(gs, "0") == nil {
		t.Error("CUDA_VISIBLE_DEVICES on a one-GPU machine skipped the check")
	}
	// Two GPUs, one busy: CUDA may hand vLLM the idle one.
	if err := s.CheckVLLMMemory(append(gs, GPUMem{Index: 1, TotalMiB: 32607, FreeMiB: 32000}), ""); err != nil {
		t.Error(err)
	}
	// argparse takes an unambiguous prefix for the option.
	if share, n := (Spec{Image: s.Image, Args: []string{"serve", "/m", "--gpu-memory-util", "0.5", "--tensor-parallel", "2"}}).VLLMMemory(); share != 0.5 || n != 2 {
		t.Errorf("prefix: %v %v", share, n)
	}
	// The spellings vLLM takes, and the last one wins.
	u := Spec{Image: s.Image, Args: []string{"serve", "/m", "--gpu_memory_utilization", "0.9", "--gpu-memory-utilization=0.5"}}
	if share, _ := u.VLLMMemory(); share != 0.5 {
		t.Errorf("share %v", share)
	}
	u.SetVLLMMemory(0.4)
	if want := []string{"serve", "/m", "--gpu-memory-utilization", "0.4"}; !slices.Equal(u.Args, want) {
		t.Errorf("%q", u.Args)
	}
	s.SetVLLMMemory(0.5)
	if share, _ := s.VLLMMemory(); share != 0.5 || slices.Contains(s.Args, "--gpu-memory-utilization=0.9") {
		t.Errorf("%v %q", share, s.Args)
	}
	if err := s.CheckVLLMMemory(gs, ""); err != nil {
		t.Error(err)
	}
	if (Spec{Image: "lmsysorg/sglang:x"}).CheckVLLMMemory(gs, "") != nil {
		t.Error("checked a recipe that isn't vLLM's")
	}
}

func TestNativeCause(t *testing.T) {
	state := t.TempDir()
	_ = os.MkdirAll(Dir(state), 0o755)
	log := "(EngineCore pid=1) ERROR [core.py:1] ValueError: Free memory on device cuda:0 (28.17/31.37 GiB) is less than desired\nTraceback...\nRuntimeError: Engine core initialization failed. See root cause above.\n"
	_ = os.WriteFile(LogFile(state, "afk-x"), []byte(log), 0o644)
	if got := NativeCause(state, "afk-x"); !strings.HasPrefix(got, "ValueError: Free memory") {
		t.Errorf("%q", got)
	}
	// A failed kernel build: the compiler's line, not Ninja's wrapper.
	log = "(EngineCore pid=1) ERROR [jit.py:1] /venv/include/crt/host_config.h:12:2: #error \"CUDA compiler and CUDA toolkit headers are incompatible\"\nninja: build stopped\n(EngineCore pid=1) ERROR [core.py:1] RuntimeError: Ninja build failed. Ninja output: [1/3] nvcc ...\nRuntimeError: Engine core initialization failed. See root cause above.\n"
	_ = os.WriteFile(LogFile(state, "afk-x"), []byte(log), 0o644)
	if got := NativeCause(state, "afk-x"); got != `RuntimeError: Ninja build failed; the compiler said: /venv/include/crt/host_config.h:12:2: #error "CUDA compiler and CUDA toolkit headers are incompatible"` {
		t.Errorf("%q", got)
	}
}

// A GPU row nvidia-smi can't fill ("[N/A]") turns the check off: that
// GPU might be the one with room.
func TestGPUMemoryUnreadableRow(t *testing.T) {
	look := func(string) (string, error) { return "/bin/nvidia-smi", nil }
	for out, want := range map[string]int{
		"0, 32607, 29000\n1, 24576, 20000\n": 2,
		"0, 32607, 29000\n1, [N/A], [N/A]\n": 0,
		"0, 32607, 29000\n\n":                1,
		"0, 32607\n":                         0,
	} {
		r := Runner{Out: func(context.Context, string, ...string) ([]byte, error) { return []byte(out), nil }}
		if got := len(GPUMemory(context.Background(), r, look)); got != want {
			t.Errorf("%q: %d GPUs, want %d", out, got, want)
		}
	}
}
