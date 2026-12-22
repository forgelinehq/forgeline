package server

import (
	"context"
	"strings"
)

// Reports: what a team or workflow that runs by itself (a schedule, a webhook, a failed pipeline) found. Nobody is
// watching such a run, so its end is put on Home and Notifications. A run a person started is not reported: they are
// looking at it.

const (
	noticeReport = "report"
	reportDone   = "finished"
	reportFailed = "failed"
	manualRun    = "manual"
)

// report records the end of an unattended run. It is best effort: the run is already saved.
func (s *Server) report(ctx context.Context, name, link, answer, failure string) {
	n := Notice{Who: oneLine(name), Kind: noticeReport, Status: reportDone, What: headline(answer), Link: link}
	if failure != "" {
		n.Status, n.What = reportFailed, oneLine(failure)
	}
	if _, err := s.raise(context.WithoutCancel(ctx), n); err != nil {
		s.log.Error("reporting a run", "name", name, "err", err)
	}
}

// headline is the first line of an answer that says something, without Markdown's marks.
func headline(answer string) string {
	for _, line := range strings.Split(answer, "\n") {
		if line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "#*>`-_ ")); line != "" {
			return oneLine(strings.ReplaceAll(line, "**", ""))
		}
	}
	return "It finished without writing anything."
}

// lastOutput is what a workflow run said last: the latest agent step or node that wrote something.
func lastOutput(run WFRun) string {
	for i := len(run.Visits) - 1; i >= 0; i-- {
		if out := run.Visits[i].Output; out != "" {
			return out
		}
	}
	for i := len(run.Stages) - 1; i >= 0; i-- {
		for k := len(run.Stages[i].Steps) - 1; k >= 0; k-- {
			if out := run.Stages[i].Steps[k].Output; out != "" {
				return out
			}
		}
	}
	return ""
}
