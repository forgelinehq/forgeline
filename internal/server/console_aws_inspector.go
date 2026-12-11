package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Amazon Inspector findings for the assistant and agents, read-only and summarised: the active findings worst first,
// with counts by severity, so a long account does not reach the model as a list cut off in the middle. A maintainer
// asked an agent for Inspector findings through call_aws, which is for administrators only and so is refused in a
// workflow, and whose raw output was cut off.

const (
	inspectorMaxItems = 1000 // findings read per call
	inspectorShowMax  = 80
)

var inspectorSeverities = []string{"CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL", "UNTRIAGED"}

type inspectorFinding struct {
	Severity        string   `json:"severity"`
	Title           string   `json:"title"`
	Type            string   `json:"type"`
	FixAvailable    string   `json:"fixAvailable"`
	ExploitAvailble string   `json:"exploitAvailable"`
	InspectorScore  *float64 `json:"inspectorScore"`
	Epss            *struct {
		Score float64 `json:"score"`
	} `json:"epss"`
	Resources []struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Details struct {
			ECR *struct {
				Repository string   `json:"repositoryName"`
				Tags       []string `json:"imageTags"`
			} `json:"awsEcrContainerImage"`
			EC2 *struct {
				Platform string `json:"platform"`
			} `json:"awsEc2Instance"`
			Lambda *struct {
				Name string `json:"functionName"`
			} `json:"awsLambdaFunction"`
		} `json:"details"`
	} `json:"resources"`
	Package *struct {
		ID       string `json:"vulnerabilityId"`
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Fixed   string `json:"fixedInVersion"`
		} `json:"vulnerablePackages"`
	} `json:"packageVulnerabilityDetails"`
}

func (f inspectorFinding) resource() string {
	if len(f.Resources) == 0 {
		return "an unnamed resource"
	}
	r := f.Resources[0]
	switch {
	case r.Details.ECR != nil:
		name := "ECR image " + r.Details.ECR.Repository
		if len(r.Details.ECR.Tags) > 0 {
			name += ":" + strings.Join(r.Details.ECR.Tags, ",")
		}
		return name
	case r.Details.Lambda != nil:
		return "Lambda function " + r.Details.Lambda.Name
	}
	id := r.ID
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(r.Type, "_", " ")), "aws ") + " " + id
}

// group is the service a finding belongs to: the repository of an image, the name of a function, or the instance.
func (f inspectorFinding) group() string {
	if len(f.Resources) == 0 {
		return "(no resource)"
	}
	r := f.Resources[0]
	switch {
	case r.Details.ECR != nil && r.Details.ECR.Repository != "":
		return r.Details.ECR.Repository
	case r.Details.Lambda != nil && r.Details.Lambda.Name != "":
		return r.Details.Lambda.Name
	}
	return f.resource()
}

// matches says whether the finding is about something whose name holds text (a repository, tag, function, id).
func (f inspectorFinding) matches(text string) bool {
	text = strings.ToLower(text)
	for _, r := range f.Resources {
		hay := r.ID + " " + r.Type
		if r.Details.ECR != nil {
			hay += " " + r.Details.ECR.Repository + " " + strings.Join(r.Details.ECR.Tags, " ")
		}
		if r.Details.Lambda != nil {
			hay += " " + r.Details.Lambda.Name
		}
		if strings.Contains(strings.ToLower(hay), text) {
			return true
		}
	}
	return false
}

func (f inspectorFinding) line() string {
	var b strings.Builder
	fmt.Fprintf(&b, "- [%s] ", f.Severity)
	if f.Package != nil && f.Package.ID != "" {
		b.WriteString(f.Package.ID)
		for i, p := range f.Package.Packages {
			if i == 2 {
				fmt.Fprintf(&b, " and %d more packages", len(f.Package.Packages)-2)
				break
			}
			fmt.Fprintf(&b, " in %s %s", p.Name, p.Version)
			if p.Fixed != "" && p.Fixed != "NotAvailable" {
				fmt.Fprintf(&b, " (fixed in %s)", p.Fixed)
			}
		}
	} else {
		b.WriteString(truncate(f.Title, 140))
	}
	fmt.Fprintf(&b, " on %s", f.resource())
	var extra []string
	if f.FixAvailable != "" {
		extra = append(extra, "fix available: "+strings.ToLower(f.FixAvailable))
	}
	if f.ExploitAvailble != "" {
		extra = append(extra, "known exploit: "+strings.ToLower(f.ExploitAvailble))
	}
	if f.Epss != nil {
		extra = append(extra, fmt.Sprintf("EPSS %.3f", f.Epss.Score))
	}
	if f.InspectorScore != nil {
		extra = append(extra, fmt.Sprintf("score %.1f", *f.InspectorScore))
	}
	if len(extra) > 0 {
		b.WriteString(" · " + strings.Join(extra, " · "))
	}
	return b.String()
}

func (s *Server) lookupInspectorFindings(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Account  string `json:"account"`
		Severity string `json:"severity"`
		Resource string `json:"resource"`
		Limit    int    `json:"limit"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if a.Account == "" {
		a.Account = primaryAccount
	}
	a.Severity = strings.ToUpper(strings.TrimSpace(a.Severity))
	if a.Severity != "" && !contains(inspectorSeverities, a.Severity) {
		return "", errors.New("severity: critical, high, medium, low or informational")
	}
	if a.Limit < 1 || a.Limit > inspectorShowMax {
		a.Limit = 40
	}
	off, err := s.awsServicesOff(ctx)
	if err != nil {
		return "", errors.New("the access policy could not be read, so Inspector findings are not shown until it can")
	}
	if off[svcOther] {
		return "", errors.New("an administrator turned off the AI's access to other AWS services, which includes Amazon Inspector")
	}
	st, err := s.awsFor(ctx, a.Account)
	if err != nil {
		return "", err
	}
	if !st.Enabled {
		return "", errors.New("AWS is not connected to this Forgeline server")
	}
	a.Resource = strings.TrimSpace(a.Resource)
	filter := map[string]any{"findingStatus": []map[string]string{{"comparison": "EQUALS", "value": "ACTIVE"}}}
	if a.Severity != "" {
		filter["severity"] = []map[string]string{{"comparison": "EQUALS", "value": a.Severity}}
	}
	read := func(filter map[string]any) ([]byte, error) {
		fc, _ := json.Marshal(filter)
		return s.aws(ctx, st, "inspector2", "list-findings", "--filter-criteria", string(fc),
			"--sort-criteria", `{"field":"SEVERITY","sortOrder":"DESC"}`, "--max-items", fmt.Sprint(inspectorMaxItems))
	}
	var out []byte
	if a.Resource != "" {
		// A service is usually an image repository: ask AWS for its findings alone, so the first 1000 are all of them.
		byRepo := map[string]any{}
		for k, v := range filter {
			byRepo[k] = v
		}
		byRepo["ecrImageRepositoryName"] = []map[string]string{{"comparison": "PREFIX", "value": a.Resource}}
		out, err = read(byRepo)
	}
	if a.Resource == "" || err != nil || !strings.Contains(string(out), `"findings": [{`) && !strings.Contains(string(out), `"findings":[{`) {
		out, err = read(filter)
	}
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "accessdenied") || strings.Contains(low, "not authorized") {
			return "", fmt.Errorf("the connection for %s may not read Amazon Inspector (it needs inspector2:ListFindings): %v", a.Account, err)
		}
		if strings.Contains(low, "validationexception") || strings.Contains(low, "not enabled") {
			return "", fmt.Errorf("Amazon Inspector is not turned on for %s in %s, so it has no findings to read", a.Account, st.Region)
		}
		return "", err
	}
	var resp struct {
		Findings []inspectorFinding `json:"findings"`
		Next     string             `json:"NextToken"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", errors.New("could not read what Amazon Inspector returned")
	}
	fs := resp.Findings
	if a.Resource != "" {
		kept := fs[:0:0]
		for _, f := range fs {
			if f.matches(a.Resource) {
				kept = append(kept, f)
			}
		}
		fs = kept
	}
	return formatInspector(a.Account, st.Region, a.Severity, a.Resource, a.Limit, fs, resp.Next != ""), nil
}

// formatInspector is the findings as the model reads them: counts first, then the worst, one line each.
func formatInspector(account, region, severity, resource string, limit int, fs []inspectorFinding, more bool) string {
	rank := map[string]int{}
	for i, sev := range inspectorSeverities {
		rank[sev] = i
	}
	sort.SliceStable(fs, func(i, j int) bool {
		if rank[fs[i].Severity] != rank[fs[j].Severity] {
			return rank[fs[i].Severity] < rank[fs[j].Severity]
		}
		return fs[i].ExploitAvailble == "YES" && fs[j].ExploitAvailble != "YES"
	})
	count := map[string]int{}
	byType := map[string]int{}
	for _, f := range fs {
		count[f.Severity]++
		if len(f.Resources) > 0 {
			byType[strings.TrimPrefix(f.Resources[0].Type, "AWS_")]++
		}
	}
	var b strings.Builder
	scope := "active findings"
	if severity != "" {
		scope = "active " + strings.ToLower(severity) + " findings"
	}
	if resource != "" {
		scope += " for " + resource
	}
	fmt.Fprintf(&b, "Amazon Inspector, account %s, region %s: %d %s", account, region, len(fs), scope)
	if more {
		fmt.Fprintf(&b, " (the first %d; there are more)", len(fs))
	}
	b.WriteString(".\nBy severity:")
	for _, sev := range inspectorSeverities {
		if count[sev] > 0 {
			fmt.Fprintf(&b, " %s %d,", strings.ToLower(sev), count[sev])
		}
	}
	text := strings.TrimSuffix(b.String(), ",")
	b.Reset()
	b.WriteString(text)
	if len(byType) > 0 {
		types := make([]string, 0, len(byType))
		for t, n := range byType {
			types = append(types, fmt.Sprintf("%s %d", strings.ToLower(strings.ReplaceAll(t, "_", " ")), n))
		}
		sort.Strings(types)
		b.WriteString(".\nBy resource type: " + strings.Join(types, ", "))
	}
	// Per service: the question people ask ("how many criticals and highs in submission-prod") is answered here in a line.
	type tally struct {
		name string
		by   map[string]int
		n    int
	}
	groups := map[string]*tally{}
	for _, f := range fs {
		g := groups[f.group()]
		if g == nil {
			g = &tally{name: f.group(), by: map[string]int{}}
			groups[f.group()] = g
		}
		g.by[f.Severity]++
		g.n++
	}
	if len(groups) > 1 || resource != "" {
		list := make([]*tally, 0, len(groups))
		for _, g := range groups {
			list = append(list, g)
		}
		sort.Slice(list, func(i, j int) bool {
			a, c := list[i], list[j]
			if a.by["CRITICAL"] != c.by["CRITICAL"] {
				return a.by["CRITICAL"] > c.by["CRITICAL"]
			}
			if a.by["HIGH"] != c.by["HIGH"] {
				return a.by["HIGH"] > c.by["HIGH"]
			}
			return a.name < c.name
		})
		b.WriteString(".\nBy service (critical/high/medium/low):")
		for i, g := range list {
			if i == 30 {
				fmt.Fprintf(&b, "\n  and %d more", len(list)-30)
				break
			}
			fmt.Fprintf(&b, "\n  %s: %d/%d/%d/%d", g.name, g.by["CRITICAL"], g.by["HIGH"], g.by["MEDIUM"], g.by["LOW"])
		}
	}
	if len(fs) == 0 {
		return b.String() + ".\nNo active findings. That means Inspector found nothing open; check it scans the resources you expect."
	}
	fmt.Fprintf(&b, ".\nWorst first (showing %d):\n", min(limit, len(fs)))
	for i, f := range fs {
		if i == limit || b.Len() > maxLookupResult-700 {
			fmt.Fprintf(&b, "%d more not shown; ask again with a severity and a resource, or a smaller limit, to see them.\n", len(fs)-i)
			break
		}
		b.WriteString(f.line() + "\n")
	}
	return b.String()
}
