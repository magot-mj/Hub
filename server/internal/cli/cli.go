package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hub/server/internal/model"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const DefaultURL = "http://127.0.0.1:8760"

type client struct {
	baseURL string
	token   string
	http    *http.Client
}

func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ctl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", envOr("HUB_URL", DefaultURL), "Hub API URL")
	token := fs.String("token", os.Getenv("HUB_TOKEN"), "Optional admin bearer token")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		printUsage(stderr)
		return 2
	}

	c := &client{
		baseURL: strings.TrimRight(strings.TrimSpace(*baseURL), "/"),
		token:   strings.TrimSpace(*token),
		http:    &http.Client{Timeout: 5 * time.Second},
	}

	var err error
	switch rest[0] {
	case "status":
		err = c.cmdStatus(stdout)
	case "reload":
		err = c.cmdReload(stdout)
	case "module":
		err = c.cmdModule(rest[1:], stdout, stderr)
	case "set":
		err = c.cmdSet(rest[1:], stdout)
	case "trigger":
		err = c.cmdTrigger(rest[1:], stdout)
	case "scene":
		err = c.cmdScene(rest[1:], stdout)
	case "audit":
		err = c.cmdAudit(rest[1:], stdout, stderr)
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		err = fmt.Errorf("unknown ctl command %q", rest[0])
	}
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func (c *client) cmdStatus(w io.Writer) error {
	var snap struct {
		Modules []struct {
			Config    model.ModuleConfig `json:"config"`
			Online    bool               `json:"online"`
			LastError string             `json:"lastError"`
		} `json:"modules"`
		LoadErrors []model.ModuleLoadError `json:"loadErrors"`
	}
	if err := c.do(http.MethodGet, "/api/snapshot", nil, &snap); err != nil {
		return err
	}
	fmt.Fprintf(w, "Modules: %d\n", len(snap.Modules))
	for _, m := range snap.Modules {
		st := "offline"
		if !m.Config.Enabled {
			st = "disabled"
		} else if m.Online {
			st = "online"
		}
		if m.LastError != "" && !m.Online {
			fmt.Fprintf(w, "  %-16s %-7s %-8s %s (%s)\n", m.Config.Id, m.Config.Class, st, m.Config.Endpoint, m.LastError)
		} else {
			fmt.Fprintf(w, "  %-16s %-7s %-8s %s\n", m.Config.Id, m.Config.Class, st, m.Config.Endpoint)
		}
	}
	for _, le := range snap.LoadErrors {
		fmt.Fprintf(w, "  [LOAD ERROR] %s: %s\n", le.File, le.Error)
	}
	return nil
}

func (c *client) cmdReload(w io.Writer) error {
	if err := c.do(http.MethodPost, "/api/reload", nil, nil); err != nil {
		return err
	}
	fmt.Fprintln(w, "Reloaded modules.d")
	return nil
}

func (c *client) cmdModule(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hub ctl module <list|add|rm> ...")
	}
	switch args[0] {
	case "list":
		return c.cmdStatus(stdout)
	case "add":
		if len(args) < 2 {
			return errors.New("usage: hub ctl module add <id> --url <endpoint> [flags]")
		}
		id := args[1]
		fs := flag.NewFlagSet("module add", flag.ContinueOnError)
		fs.SetOutput(stderr)
		ep := fs.String("url", "", "Module endpoint (http://, https://, unix://)")
		class := fs.String("class", "device", "Module class: device or app")
		name := fs.String("name", "", "Optional display name")
		uiMode := fs.String("ui-mode", "", "App UI mode: esmodule or iframe")
		uiEntry := fs.String("ui-entry", "", "App ES module entry URL")
		classA := fs.String("class-a", "", "Optional Class A endpoint for app module")
		bearer := fs.String("token", "", "Optional outbound bearer token")
		pollSec := fs.Int("poll", 10, "Fallback poll interval in seconds")
		skipProbe := fs.Bool("no-probe", false, "Skip initial GET /manifest probe for device modules")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		if strings.TrimSpace(*ep) == "" {
			return errors.New("--url is required")
		}
		if *class == "device" && !*skipProbe {
			var mf model.Manifest
			if err := c.do(http.MethodPost, "/api/modules/probe", map[string]string{
				"endpoint":    *ep,
				"bearerToken": *bearer,
			}, &mf); err != nil {
				return fmt.Errorf("probe failed (use --no-probe to add offline module anyway): %w", err)
			}
			fmt.Fprintf(stdout, "Probed %q (%d entities)\n", mf.Name, len(mf.Entities))
		}
		mod := model.ModuleConfig{
			Id:             id,
			Class:          *class,
			Name:           *name,
			Endpoint:       *ep,
			Enabled:        true,
			PollSec:        *pollSec,
			BearerToken:    *bearer,
			UIMode:         *uiMode,
			UIEntry:        *uiEntry,
			ClassAEndpoint: *classA,
		}
		if err := c.do(http.MethodPost, "/api/modules", mod, nil); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Added module %q (%s)\n", id, *ep)
		return nil
	case "rm":
		if len(args) != 2 {
			return errors.New("usage: hub ctl module rm <id>")
		}
		if err := c.do(http.MethodDelete, "/api/modules/"+url.PathEscape(args[1]), nil, nil); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Removed module %q\n", args[1])
		return nil
	default:
		return fmt.Errorf("unknown module subcommand %q", args[0])
	}
}

func (c *client) cmdSet(args []string, stdout io.Writer) error {
	if len(args) != 2 {
		return errors.New("usage: hub ctl set <module>.<entity> <value>")
	}
	modId, entId, ok := strings.Cut(args[0], ".")
	if !ok || modId == "" || entId == "" {
		return errors.New("target must be <module>.<entity>")
	}
	var val any
	if err := json.Unmarshal([]byte(args[1]), &val); err != nil {
		val = args[1]
	}
	var res model.CommandResult
	if err := c.do(http.MethodPost, "/api/modules/"+url.PathEscape(modId)+"/command", model.CommandRequest{
		Entity: entId,
		Value:  val,
	}, &res); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s (%s)\n", res.Outcome, res.Reason)
	return nil
}

func (c *client) cmdTrigger(args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return errors.New("usage: hub ctl trigger <module>.<entity>")
	}
	modId, entId, ok := strings.Cut(args[0], ".")
	if !ok || modId == "" || entId == "" {
		return errors.New("target must be <module>.<entity>")
	}
	var res model.CommandResult
	if err := c.do(http.MethodPost, "/api/modules/"+url.PathEscape(modId)+"/command", model.CommandRequest{
		Entity: entId,
	}, &res); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s (%s)\n", res.Outcome, res.Reason)
	return nil
}

func (c *client) cmdScene(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hub ctl scene <list|run|cancel|cancel-all> [id]")
	}
	switch args[0] {
	case "list":
		var snap struct {
			Automations model.Automations `json:"automations"`
			ActiveRuns  []struct {
				SceneId        string `json:"sceneId"`
				CompletedSteps int    `json:"completedSteps"`
				TotalSteps     int    `json:"totalSteps"`
			} `json:"activeRuns"`
		}
		if err := c.do(http.MethodGet, "/api/snapshot", nil, &snap); err != nil {
			return err
		}
		running := map[string]string{}
		for _, r := range snap.ActiveRuns {
			running[r.SceneId] = fmt.Sprintf(" [running %d/%d]", r.CompletedSteps, r.TotalSteps)
		}
		fmt.Fprintf(stdout, "Scenes: %d\n", len(snap.Automations.Scenes))
		for _, sc := range snap.Automations.Scenes {
			tplTag := ""
			if sc.Template {
				tplTag = " [template]"
			}
			fmt.Fprintf(stdout, "  %-18s %-22s %d step(s)%s%s\n", sc.Id, sc.Name, len(sc.Steps), tplTag, running[sc.Id])
		}
		return nil
	case "run":
		if len(args) != 2 {
			return errors.New("usage: hub ctl scene run <id>")
		}
		var info struct {
			SceneId        string `json:"sceneId"`
			CompletedSteps int    `json:"completedSteps"`
			TotalSteps     int    `json:"totalSteps"`
		}
		if err := c.do(http.MethodPost, "/api/scenes/"+url.PathEscape(args[1])+"/run", nil, &info); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Scene %q: %d/%d step(s) done\n", info.SceneId, info.CompletedSteps, info.TotalSteps)
		return nil
	case "cancel":
		if len(args) != 2 {
			return errors.New("usage: hub ctl scene cancel <id>")
		}
		var res struct {
			Cancelled bool `json:"cancelled"`
		}
		if err := c.do(http.MethodDelete, "/api/scenes/"+url.PathEscape(args[1])+"/run", nil, &res); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Cancelled %q: %v\n", args[1], res.Cancelled)
		return nil
	case "cancel-all":
		var res struct {
			Cancelled int `json:"cancelled"`
		}
		if err := c.do(http.MethodDelete, "/api/automations/runs", nil, &res); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Cancelled %d active scene run(s)\n", res.Cancelled)
		return nil
	default:
		return fmt.Errorf("unknown scene subcommand %q", args[0])
	}
}

func (c *client) cmdAudit(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stderr)
	mod := fs.String("module", "", "Filter by module id")
	limit := fs.Int("limit", 30, "Max events")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := url.Values{"limit": {fmt.Sprintf("%d", *limit)}}
	if *mod != "" {
		q.Set("module", *mod)
	}
	var resp struct {
		Events []model.AuditEvent `json:"events"`
	}
	if err := c.do(http.MethodGet, "/api/audit?"+q.Encode(), nil, &resp); err != nil {
		return err
	}
	for _, ev := range resp.Events {
		ts := time.UnixMilli(ev.TimestampMs).Format("01-02 15:04:05")
		fmt.Fprintf(stdout, "%s  %-18s %-12s %-10s %-8s %s\n", ts, ev.Actor, ev.ModuleId, ev.Action, ev.Outcome, ev.Detail)
	}
	return nil
}

func (c *client) do(method, path string, body any, dst any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.baseURL+path, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var er struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &er) == nil && er.Error != "" {
			return fmt.Errorf("HTTP %d: %s", resp.StatusCode, er.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if dst != nil && len(raw) > 0 {
		return json.Unmarshal(raw, dst)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: hub ctl [--url URL] <status|reload|module|set|trigger|scene|audit> ...")
}
