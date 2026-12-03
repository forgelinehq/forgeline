package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/forgelinehq/forgeline/internal/mcp"
)

// Built-in connectors (design note 060, decision 6). A service whose MCP server is missing, too new for the installation
// or not worth running is reached through its own web API by a few tools written here. They are an MCP server of kind
// "builtin", so discovery, the per-tool switch, definition pinning, the read-only rule, untrusted-output wrapping and the
// audit are the ones every other server gets. Every built-in tool only reads.

const mcpBuiltin = "builtin"

const (
	builtinJenkins = "jenkins"
	jenkinsMaxBody = 2 << 20
	jenkinsTailMax = 2000
)

var builtinKnown = map[string]bool{builtinJenkins: true}

var (
	jenkinsBuildWords = map[string]bool{"lastBuild": true, "lastSuccessfulBuild": true, "lastFailedBuild": true, "lastCompletedBuild": true,
		"lastStableBuild": true, "lastUnstableBuild": true, "lastUnsuccessfulBuild": true}
	jenkinsNumberRE = regexp.MustCompile(`^[0-9]{1,9}$`)
)

// jenkinsSession talks to one Jenkins. The secret holds "user:api-token"; Forgeline makes the Basic header.
type jenkinsSession struct {
	base   string // no trailing slash; may carry a context path such as /jenkins
	auth   string // the Authorization header value
	client *http.Client
}

func newJenkinsSession(srv MCPServer, secret string) (*jenkinsSession, error) {
	user, tok, ok := strings.Cut(secret, ":")
	if !ok || user == "" || tok == "" {
		return nil, errors.New("the secret for Jenkins must be user:api-token (the Jenkins user name, a colon, and an API token made on that user's page)")
	}
	return &jenkinsSession{base: strings.TrimRight(srv.URL, "/"), auth: "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+tok)), client: mcpServerClient(srv)}, nil
}

func (j *jenkinsSession) Protocol() string { return "built-in" }

func jsonSchema(props map[string]any, required ...string) json.RawMessage {
	m := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

func (j *jenkinsSession) Tools(context.Context) ([]mcp.Tool, error) {
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	job := str("The job's full name, with folders separated by a slash, for example team/service/build")
	build := str("A build number, or one of lastBuild, lastSuccessfulBuild, lastFailedBuild, lastCompletedBuild, lastStableBuild, lastUnstableBuild, lastUnsuccessfulBuild")
	ro := mcp.Annotations{ReadOnly: true}
	return []mcp.Tool{
		{Name: "status", Description: "Jenkins version, whether it is shutting down, and how many build executors it has. Use it to check the connection.", InputSchema: jsonSchema(map[string]any{}), Annotations: ro},
		{Name: "list_jobs", Description: "The jobs and folders directly inside a folder (or at the top), with their colour (blue passes, red fails) and address.",
			InputSchema: jsonSchema(map[string]any{"folder": str("A folder's full name; leave empty for the top level")}), Annotations: ro},
		{Name: "get_job", Description: "One job: whether it is buildable or queued, its health, and its last, last successful and last failed build.",
			InputSchema: jsonSchema(map[string]any{"job": job}, "job"), Annotations: ro},
		{Name: "get_build", Description: "One build: result, whether it is running, when it started, how long it took, who or what started it, and the changes in it.",
			InputSchema: jsonSchema(map[string]any{"job": job, "build": build}, "job", "build"), Annotations: ro},
		{Name: "build_log", Description: "The end of a build's console log. Returns the last lines (200 by default, at most 2000).",
			InputSchema: jsonSchema(map[string]any{"job": job, "build": build, "lines": map[string]any{"type": "integer", "description": "How many lines from the end, 1 to 2000"}}, "job", "build"), Annotations: ro},
		{Name: "queue", Description: "What is waiting in the build queue and why.", InputSchema: jsonSchema(map[string]any{}), Annotations: ro},
	}, nil
}

// jobPath turns "team/service/build" into /job/team/job/service/job/build. Nothing else from the caller reaches the URL.
func jobPath(name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("job: give the job's full name")
	}
	var b strings.Builder
	for _, seg := range strings.Split(strings.Trim(name, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "\x00\r\n\t\\?#%") || len(seg) > 200 {
			return "", fmt.Errorf("job: %q is not a job name", name)
		}
		b.WriteString("/job/" + url.PathEscape(seg))
	}
	return b.String(), nil
}

func buildRef(v any) (string, error) {
	s := strings.TrimSpace(fmt.Sprint(v))
	if f, ok := v.(float64); ok {
		s = strconv.FormatFloat(f, 'f', -1, 64)
	}
	if jenkinsNumberRE.MatchString(s) || jenkinsBuildWords[s] {
		return s, nil
	}
	return "", errors.New("build: a build number, or one of lastBuild, lastSuccessfulBuild, lastFailedBuild, lastCompletedBuild, lastStableBuild, lastUnstableBuild, lastUnsuccessfulBuild")
}

func (j *jenkinsSession) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	str := func(k string) string { s, _ := args[k].(string); return s }
	switch name {
	case "status":
		body, hdr, err := j.get(ctx, "/api/json?tree=mode,nodeDescription,numExecutors,quietingDown,useSecurity", 0)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Jenkins version: %s\n%s", hdr.Get("X-Jenkins"), pretty(body)), nil
	case "list_jobs":
		p := ""
		if f := strings.TrimSpace(str("folder")); f != "" {
			var err error
			if p, err = jobPath(f); err != nil {
				return "", errors.New(strings.Replace(err.Error(), "job:", "folder:", 1))
			}
		}
		body, _, err := j.get(ctx, p+"/api/json?tree=jobs[name,fullName,url,color,description]", 0)
		if err != nil {
			return "", err
		}
		return capJobs(body), nil
	case "get_job":
		p, err := jobPath(str("job"))
		if err != nil {
			return "", err
		}
		body, _, err := j.get(ctx, p+"/api/json?tree=name,fullName,url,color,description,buildable,inQueue,healthReport[description,score],lastBuild[number,url,result,timestamp],lastSuccessfulBuild[number],lastFailedBuild[number]", 0)
		if err != nil {
			return "", err
		}
		return pretty(body), nil
	case "get_build":
		p, ref, err := j.buildPath(args)
		if err != nil {
			return "", err
		}
		body, _, err := j.get(ctx, p+"/"+ref+"/api/json?tree=number,displayName,description,result,building,timestamp,duration,estimatedDuration,url,actions[causes[shortDescription]],changeSet[items[commitId,msg,author[fullName]]]", 0)
		if err != nil {
			return "", err
		}
		return pretty(body), nil
	case "build_log":
		p, ref, err := j.buildPath(args)
		if err != nil {
			return "", err
		}
		lines := 200
		if v, ok := args["lines"].(float64); ok {
			lines = int(v)
		}
		if lines < 1 || lines > jenkinsTailMax {
			return "", fmt.Errorf("lines: between 1 and %d", jenkinsTailMax)
		}
		return j.tail(ctx, p+"/"+ref, lines)
	case "queue":
		body, _, err := j.get(ctx, "/queue/api/json?tree=items[id,why,inQueueSince,stuck,task[name,url]]", 0)
		if err != nil {
			return "", err
		}
		return pretty(body), nil
	}
	return "", fmt.Errorf("no tool %q", name)
}

func (j *jenkinsSession) buildPath(args map[string]any) (string, string, error) {
	name, _ := args["job"].(string)
	p, err := jobPath(name)
	if err != nil {
		return "", "", err
	}
	ref, err := buildRef(args["build"])
	return p, ref, err
}

// tail reads the end of the console through Jenkins's progressive-text endpoint, which every version has: one call
// learns the size, a second reads the last part, so a log of hundreds of megabytes is never pulled whole.
func (j *jenkinsSession) tail(ctx context.Context, buildPath string, lines int) (string, error) {
	_, hdr, err := j.get(ctx, buildPath+"/logText/progressiveText?start=9999999999999", 0)
	if err != nil {
		return "", err
	}
	size, _ := strconv.ParseInt(hdr.Get("X-Text-Size"), 10, 64)
	start := size - 600<<10
	if start < 0 {
		start = 0
	}
	body, _, err := j.get(ctx, fmt.Sprintf("%s/logText/progressiveText?start=%d", buildPath, start), 700<<10)
	if err != nil {
		return "", err
	}
	all := strings.Split(strings.TrimRight(string(body), "\r\n"), "\n")
	if start > 0 && len(all) > 0 {
		all = all[1:] // the first line is cut in the middle
	}
	cut := ""
	if len(all) > lines {
		all, cut = all[len(all)-lines:], fmt.Sprintf("[showing the last %d lines]\n", lines)
	} else if start > 0 {
		cut = "[the log is longer; showing its end]\n"
	}
	return cut + strings.Join(all, "\n"), nil
}

// get makes one GET to the configured Jenkins. limit is the most bytes to read (0 is the default).
func (j *jenkinsSession) get(ctx context.Context, path string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, j.base+path, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", j.auth)
	req.Header.Set("Accept", "application/json, text/plain")
	res, err := j.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("could not reach Jenkins: %v", err)
	}
	defer res.Body.Close()
	if limit == 0 {
		limit = jenkinsMaxBody
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, limit))
	switch {
	case res.StatusCode == http.StatusUnauthorized, res.StatusCode == http.StatusForbidden:
		return nil, nil, fmt.Errorf("Jenkins refused the credentials (HTTP %d): check the user name and API token, and that the user may read this", res.StatusCode)
	case res.StatusCode == http.StatusNotFound:
		return nil, nil, errors.New("Jenkins has no such job or build (HTTP 404)")
	case res.StatusCode >= 300:
		return nil, nil, fmt.Errorf("Jenkins answered HTTP %d", res.StatusCode)
	}
	return body, res.Header, nil
}

func pretty(body []byte) string {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return strings.TrimSpace(string(body))
	}
	out, _ := json.MarshalIndent(v, "", "  ")
	return string(out)
}

// capJobs keeps a listing to a size a model can read.
func capJobs(body []byte) string {
	var v struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if json.Unmarshal(body, &v) != nil {
		return pretty(body)
	}
	note := ""
	if len(v.Jobs) > 200 {
		note = fmt.Sprintf("\n[%d jobs here; showing 200. Ask for a folder to narrow it.]", len(v.Jobs))
		v.Jobs = v.Jobs[:200]
	}
	out, _ := json.MarshalIndent(v.Jobs, "", "  ")
	return string(out) + note
}
