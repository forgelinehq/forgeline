package server

import (
	"regexp"
	"strings"
)

// The kind of an AWS change (design note 056, step 2). The server decides it from the service, the operation and what
// the parameters say, never the model. Anything it cannot place is destructive, so a new or odd operation is never
// treated as harmless.

type changeKind string

const (
	kindRead        changeKind = "read"
	kindOrdinary    changeKind = "ordinary"    // creates, tags, starts or adjusts: runs
	kindNotable     changeKind = "notable"     // runs, and administrators are told
	kindDestructive changeKind = "destructive" // waits for the typed name, and administrators are alerted
)

var (
	readVerb = regexp.MustCompile(`^(describe|list|get|head|batch-get|query|scan|lookup|search|select|check|validate|estimate|simulate|test)`)
	// Verbs that only add or adjust. A verb not here is destructive: delete, terminate, stop, remove, purge, empty, untag and the rest.
	ordinaryVerb = regexp.MustCompile(`^(create|run|start|tag|authorize|add|put|update|modify|set|register|send|publish|subscribe|invoke|increase|scale|reboot|resume|import|copy|apply|allow|attach|associate|enable|upload|put|restore|tag-resource|create-)`)
	// Operations that change who can reach something or what may be done to it.
	notableOp = regexp.MustCompile(`(?i)(policy|permission|acl|publicaccess|public-access|authorize|ingress|egress|trust|assumerole|accesskey|access-key|mfa|share|attribute|encryption|snapshot-attribute)`)
	// Services whose any change is notable: access and identity.
	notableService = map[string]bool{"iam": true, "organizations": true, "account": true, "sso-admin": true, "identitystore": true, "sts": true, "ram": true, "kms": true, "acm": true, "ssm": true}
	// Services that hold the record of what happened: stopping or deleting in them is destructive, anything else notable.
	guardService = map[string]bool{"cloudtrail": true, "config": true, "guardduty": true, "securityhub": true, "logs": true, "cloudwatch": true, "inspector2": true, "accessanalyzer": true}
	// In a service that records what happened, only these are not a risk to the record: a change to what is kept or watched is.
	guardSafeVerb = regexp.MustCompile(`^(create|start|tag|enable)`)
	openToWorld   = regexp.MustCompile(`(0\.0\.0\.0/0|::/0|"\*"|AllUsers|AuthenticatedUsers|PublicRead)`)
	costlySize    = regexp.MustCompile(`(?i)(\d+xlarge|metal|p[2-5][a-z]*\.|g[3-6][a-z]*\.|inf\d\.|trn\d\.|\.(8|12|16|24|32|48)xlarge)`)
)

// kindOf says which kind a call is. args is the call's parameters (JSON) or the options of a command, searched for the
// few things that make an otherwise ordinary change worth knowing.
func kindOf(service, operation, args string) changeKind {
	service = strings.ToLower(service)
	op := strings.ToLower(kebab(operation))
	if readVerb.MatchString(op) {
		return kindRead
	}
	switch {
	case guardService[service] && !guardSafeVerb.MatchString(op):
		return kindDestructive
	case service == "cloudformation" && strings.HasPrefix(op, "update-stack"), service == "cloudformation" && strings.HasPrefix(op, "execute-change-set"):
		return kindDestructive // can replace or remove what the stack made
	case !ordinaryVerb.MatchString(op):
		return kindDestructive
	}
	if guardService[service] || notableService[service] || notableOp.MatchString(op) || openToWorld.MatchString(args) || costlySize.MatchString(args) {
		return kindNotable
	}
	return kindOrdinary
}

// kebab turns ListClusters into list-clusters; a name already in kebab case is unchanged.
func kebab(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r + 32)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var kindRank = map[changeKind]int{kindRead: 0, kindOrdinary: 1, kindNotable: 2, kindDestructive: 3}

// worst is the kind of a list of calls: the worst of them.
func worstKind(calls []scriptCall) changeKind {
	k := kindRead
	for _, c := range calls {
		if n := kindOf(c.Service, c.Operation, c.Args); kindRank[n] > kindRank[k] {
			k = n
		}
	}
	return k
}
