package server

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// Open accounts (design note 056, step 4). An administrator opens an account; administrators and the developers granted
// on it then change it with call_aws without being asked, except that a destructive change needs the resource's name
// typed, and an administrator is told of anything worth knowing. The credential is unchanged: what the AWS role allows is
// still the outer limit.

// A developer never runs these services directly, because someone who may change roles and policies can give themselves
// the whole account. They stay proposals an administrator runs.
var accessServices = map[string]bool{"iam": true, "organizations": true, "account": true, "sso-admin": true, "identitystore": true, "sts": true}

// Turning off the record of what happened is for administrators only.
var recordServices = map[string]bool{"cloudtrail": true, "config": true}

const maxTypedNames = 3 // more than this and the person types how many instead

// openAccount says whether an account is open and whether this person may change it that way: administrators always,
// developers only when granted on that account.
func (s *Server) openAccess(ctx context.Context, account string, p Principal) (open, may bool) {
	if account == "" {
		account = primaryAccount
	}
	d, err := s.loadPermissions(ctx)
	if err != nil {
		return false, false
	}
	granted, open := d.Open[account]
	if !open {
		return false, false
	}
	switch {
	case p.Role.AtLeast(authn.Admin):
		return true, true
	case p.Role.AtLeast(authn.Developer):
		return true, slices.Contains(granted, p.UserID)
	}
	return true, false
}

// targetsOf is the resources a command names: the values of options that name one (--instance-ids, --bucket,
// --db-instance-identifier, --cluster) and any word standing alone after the operation (s3 rb s3://name).
func targetsOf(args []string) []string {
	var out []string
	named := false
	for _, t := range args[2:] {
		if strings.HasPrefix(t, "--") {
			name, value, has := strings.Cut(t, "=")
			named = namesAResource(name)
			if named && has {
				out = append(out, value)
			}
			continue
		}
		if named {
			out = append(out, t)
		}
	}
	// A word standing alone belongs to the operation (a path, a name), not to an option.
	seenOption := false
	for _, t := range args[2:] {
		if strings.HasPrefix(t, "--") {
			seenOption = true
			continue
		}
		if !seenOption {
			out = append(out, t)
		}
	}
	return uniqueSorted(out)
}

func namesAResource(opt string) bool {
	opt = strings.TrimPrefix(opt, "--")
	switch opt {
	case "cluster", "service", "bucket", "key", "table", "queue-url", "domain", "stack-name", "function-name":
		return true
	}
	for _, suf := range []string{"-id", "-ids", "-name", "-names", "-identifier", "-identifiers", "-arn", "-arns", "-bucket", "-url"} {
		if strings.HasSuffix(opt, suf) {
			return true
		}
	}
	return false
}

func uniqueSorted(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range in {
		if x != "" && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	return out
}

// typedName is what a person types for one resource. A resource given as an address (an SQS queue's) is confirmed by its
// last part, the queue's name, because nobody should have to type a ninety-character address.
func typedName(target string) string {
	if strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "http://") {
		if i := strings.LastIndex(strings.TrimRight(target, "/"), "/"); i >= 0 && i < len(target)-1 {
			return strings.TrimRight(target, "/")[i+1:]
		}
	}
	return target
}

// confirmation is what the person must type for a destructive change, and the question that asks for it.
func confirmation(service, op string, targets []string) (question, want string) {
	short := make([]string, len(targets))
	for i, t := range targets {
		short[i] = typedName(t)
	}
	switch {
	case len(targets) == 0:
		return fmt.Sprintf("This cannot be placed on one named resource, and it can delete or remove something: aws %s %s. To go ahead, type the operation name: %s", service, op, op), op
	case len(targets) > maxTypedNames:
		return fmt.Sprintf("This is destructive and names %d resources (aws %s %s). To go ahead, type how many: %d", len(targets), service, op, len(targets)), strconv.Itoa(len(targets))
	}
	return fmt.Sprintf("This is destructive: aws %s %s on %s. To go ahead, type the name of each resource, separated by spaces: %s", service, op, strings.Join(targets, ", "), strings.Join(short, " ")), strings.Join(short, " ")
}

// typedRight compares what was typed with what was asked for, ignoring case of nothing: names are exact.
func typedRight(answer, want string) bool {
	a, w := strings.Fields(strings.ReplaceAll(answer, ",", " ")), strings.Fields(want)
	sort.Strings(a)
	sort.Strings(w)
	return slices.Equal(a, w)
}

// permitOpenChange runs the open-account rules for one command. It returns a function to call when the command has
// ended, which settles the notice that announced it, or an error saying why it must not run.
func (s *Server) permitOpenChange(ctx context.Context, p Principal, account string, args []string, region, shown string, refuse func(string) error) (func(error), error) {
	service, op := strings.ToLower(args[0]), args[1]
	opts := strings.Join(args[2:], " ")
	kind := kindOf(service, op, opts)
	if kind == kindRead {
		kind = kindOrdinary
	}
	isAdmin := p.Role.AtLeast(authn.Admin)
	if !isAdmin && accessServices[service] {
		return nil, refuse(service + " changes decide who may do what, so they are a proposal an administrator runs (propose_aws_change)")
	}
	if !isAdmin && recordServices[service] && kind == kindDestructive {
		return nil, refuse("turning off the record of what happened (" + service + ") is for administrators only")
	}
	d, err := s.loadPermissions(ctx)
	if err != nil {
		return nil, refuse("the permission rules could not be read, so nothing is changed until they can")
	}
	if dec := d.decide(p, permToolAWS, "aws "+strings.Join(args, " ")); dec.Effect == permDeny {
		return nil, refuse(dec.Why)
	}
	targets := targetsOf(args)
	what := service + " " + op
	if len(targets) > 0 {
		what += " " + truncate(strings.Join(targets, " "), 150)
	}
	if kind == kindDestructive {
		ask := askerFrom(ctx)
		if ask == nil {
			return nil, refuse("this is destructive and needs the resource's name typed by a person, and nobody is here to type it")
		}
		question, want := confirmation(service, op, targets)
		ans, err := ask(question, nil)
		if err != nil {
			return nil, refuse(err.Error())
		}
		if !typedRight(ans, want) {
			return nil, refuse("what you typed did not match, so it did not run")
		}
	}
	if kind == kindNotable || kind == kindDestructive {
		nk := noticeNotable
		if kind == kindDestructive {
			nk = noticeDestructive
		}
		n, err := s.raise(ctx, Notice{Who: p.Name, Kind: nk, What: what, Account: s.accountName(ctx, account), Region: region})
		if err != nil {
			return nil, refuse(err.Error())
		}
		_ = s.audit(ctx, p, "", "assistant.cli.change", "aws/"+account, "open account, "+string(kind)+": "+truncate(shown, 300), true)
		return func(runErr error) {
			if runErr != nil {
				s.settle(ctx, n.ID, noticeFailed)
				return
			}
			s.settle(ctx, n.ID, noticeDone)
		}, nil
	}
	_ = s.audit(ctx, p, "", "assistant.cli.change", "aws/"+account, "open account, ordinary: "+truncate(shown, 300), true)
	return func(error) {}, nil
}

func (s *Server) accountName(ctx context.Context, id string) string {
	if id == "" || id == primaryAccount {
		return "Primary connection"
	}
	var a AWSAccount
	if s.docs.Get(ctx, kindAWSAccount, id, &a) == nil && a.Name != "" {
		return a.Name
	}
	return id
}

// handlePutAccountOpen opens an account to administrators and the developers granted on it, or protects it again.
func (s *Server) handlePutAccountOpen(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Open       *bool    `json:"open"`
		Developers []string `json:"developers"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	if q.Open == nil {
		writeError(w, http.StatusBadRequest, "say open: true or false")
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	if id != primaryAccount {
		var a AWSAccount
		if err := s.docs.Get(ctx, kindAWSAccount, id, &a); err != nil {
			writeError(w, http.StatusNotFound, "no such account")
			return
		}
	}
	var granted []string
	if *q.Open {
		if len(q.Developers) > 50 {
			writeError(w, http.StatusBadRequest, "developers: at most 50")
			return
		}
		for _, name := range q.Developers {
			var u User
			if err := s.docs.Get(ctx, kindUser, strings.ToLower(strings.TrimSpace(name)), &u); err != nil || u.Disabled || u.Role != authn.Developer {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("developers: %q is not a developer (administrators already may; viewers cannot)", name))
				return
			}
			granted = append(granted, u.ID)
		}
		granted = uniqueSorted(granted)
	}
	permMu.Lock()
	defer permMu.Unlock()
	d, err := s.loadPermissions(ctx)
	if err != nil {
		s.internalError(w, "reading the permissions", err)
		return
	}
	if d.Open == nil {
		d.Open = map[string][]string{}
	}
	if *q.Open {
		if granted == nil {
			granted = []string{}
		}
		d.Open[id] = granted
	} else {
		delete(d.Open, id)
	}
	if err := s.docs.Put(ctx, kindSettings, idPermissions, d); err != nil {
		s.internalError(w, "saving the account setting", err)
		return
	}
	detail := "protected: a change is a proposal a different administrator approves"
	if *q.Open {
		detail = "open: administrators and these developers change it without approval: " + strings.Join(granted, ", ")
	}
	s.auditReq(r, "assistant.permission.account.open", "integration/aws/"+id, s.accountName(ctx, id)+": "+detail, true)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "open": *q.Open, "developers": granted})
}
