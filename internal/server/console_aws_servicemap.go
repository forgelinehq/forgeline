package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// The service map (note 066, decision 5): the person's ECS services with the names that belong together, the cluster, the
// service, the image repository and tag, the digest that is running, and what the tag points to now. A model that has to
// guess these from separate lists mixes up "snap", "vib" and "irsvc", and reads the `latest` tag where a digest is running.
// One read-only lookup gives it the facts to start from. It reads ECS and ECR only, and obeys the same switch as the inventory.

const (
	maxMapClusters = 20
	maxMapServices = 60
	maxMapTags     = 40
	mapParallel    = 6
)

type mapImage struct {
	Container string
	Image     string
	Repo, Tag string
	Digest    string // what runs
	Tasks     int
	TagDigest string // what the tag points to now (ECR)
	TagPushed string
}

type mapService struct {
	Cluster, Name, Status, TaskDef string
	Desired, Running               int
	Images                         []mapImage
	Note                           string // what could not be read
}

// imageParts splits an image reference: registry host, repository, tag or digest.
func imageParts(image string) (host, repo, tag, digest string) {
	rest := image
	if i := strings.Index(rest, "@"); i >= 0 {
		rest, digest = rest[:i], rest[i+1:]
	}
	if i := strings.Index(rest, "/"); i >= 0 && (strings.ContainsAny(rest[:i], ".:") || rest[:i] == "localhost") {
		host, rest = rest[:i], rest[i+1:]
	}
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		rest, tag = rest[:i], rest[i+1:]
	}
	return host, rest, tag, digest
}

func (s *Server) lookupServiceMap(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Account string `json:"account"`
		Name    string `json:"name"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	if a.Account == "" {
		a.Account = primaryAccount
	}
	a.Name = strings.ToLower(strings.TrimSpace(a.Name))
	st, err := s.awsFor(ctx, a.Account)
	if err != nil {
		return "", err
	}
	if !st.Enabled {
		return "", errors.New("AWS is not connected to this Forgeline server")
	}
	off, err := s.awsServicesOff(ctx)
	if err != nil {
		return "", errors.New("the access policy could not be read, so the service map is not shown until it can")
	}
	if off[awsSwitchForInventory("ecs")] {
		return "", errors.New("an administrator turned off the AI's access to ECS, so there is no service map")
	}

	out, err := s.aws(ctx, st, "ecs", "list-clusters")
	if err != nil {
		return "", err
	}
	var lc struct{ ClusterArns []string }
	if json.Unmarshal(out, &lc) != nil {
		return "", errors.New("could not read the list of clusters")
	}
	clusters := lc.ClusterArns
	more := ""
	// A name is matched against every cluster's services, so the cap that keeps an unfiltered map small does not apply to it.
	if limit := maxMapClusters; a.Name == "" && len(clusters) > limit {
		more = fmt.Sprintf(" The first %d of %d clusters are shown; give a name (a cluster, service or repository) to find another.", limit, len(clusters))
		clusters = clusters[:limit]
	} else if len(clusters) > 4*maxMapClusters {
		more = fmt.Sprintf(" Only the first %d of %d clusters were searched.", 4*maxMapClusters, len(clusters))
		clusters = clusters[:4*maxMapClusters]
	}

	// Services of every cluster, then the filter, so a name may be a cluster, a service or a repository.
	var (
		mu       sync.Mutex
		svcs     []*mapService
		notes    []string
		wg       sync.WaitGroup
		sem      = make(chan struct{}, mapParallel)
		throttle = func(f func()) {
			sem <- struct{}{}
			defer func() { <-sem }()
			f()
		}
	)
	note := func(format string, args ...any) {
		mu.Lock()
		notes = append(notes, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	for _, arn := range clusters {
		cname := lastSegment(arn)
		wg.Add(1)
		go func() {
			defer wg.Done()
			throttle(func() {
				lo, err := s.aws(ctx, st, "ecs", "list-services", "--cluster", cname)
				if err != nil {
					note("cluster %s: %s", cname, inventoryError(err))
					return
				}
				var ls struct{ ServiceArns []string }
				if json.Unmarshal(lo, &ls) != nil {
					return
				}
				for i := 0; i < len(ls.ServiceArns); i += 10 {
					do, err := s.aws(ctx, st, append([]string{"ecs", "describe-services", "--cluster", cname, "--services"}, ls.ServiceArns[i:min(i+10, len(ls.ServiceArns))]...)...)
					if err != nil {
						note("cluster %s: %s", cname, inventoryError(err))
						return
					}
					var ds struct {
						Services []struct {
							ServiceName    string
							Status         string
							DesiredCount   int
							RunningCount   int
							TaskDefinition string
						}
					}
					if json.Unmarshal(do, &ds) != nil {
						continue
					}
					mu.Lock()
					for _, x := range ds.Services {
						svcs = append(svcs, &mapService{Cluster: cname, Name: x.ServiceName, Status: x.Status, Desired: x.DesiredCount, Running: x.RunningCount, TaskDef: x.TaskDefinition})
					}
					mu.Unlock()
				}
			})
		}()
	}
	wg.Wait()
	sort.Slice(svcs, func(i, j int) bool {
		if svcs[i].Cluster != svcs[j].Cluster {
			return svcs[i].Cluster < svcs[j].Cluster
		}
		return svcs[i].Name < svcs[j].Name
	})

	// A name is a cluster or a service. When it is neither, it may be an image repository: that is found after the images are read.
	byRepo := false
	if a.Name != "" {
		kept := svcs[:0:0]
		for _, x := range svcs {
			if strings.Contains(strings.ToLower(x.Cluster+" "+x.Name), a.Name) {
				kept = append(kept, x)
			}
		}
		if len(kept) == 0 && len(svcs) > 0 {
			byRepo = true // read the images of every service (up to the cap) and keep those from that repository
		} else {
			svcs = kept
		}
	}
	if len(svcs) > maxMapServices {
		more += fmt.Sprintf(" The first %d of %d services are shown; give a name to narrow it.", maxMapServices, len(svcs))
		svcs = svcs[:maxMapServices]
	}
	tdCache := map[string][]struct{ Name, Image string }{}
	var tdMu sync.Mutex
	for _, x := range svcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			throttle(func() {
				// What runs: the containers of the running tasks, with the digest each was started from.
				if x.Running > 0 {
					lt, err := s.aws(ctx, st, "ecs", "list-tasks", "--cluster", x.Cluster, "--service-name", x.Name, "--desired-status", "RUNNING")
					var tl struct{ TaskArns []string }
					if err == nil && json.Unmarshal(lt, &tl) == nil && len(tl.TaskArns) > 0 {
						if len(tl.TaskArns) > 100 {
							tl.TaskArns = tl.TaskArns[:100]
						}
						dt, err := s.aws(ctx, st, append([]string{"ecs", "describe-tasks", "--cluster", x.Cluster, "--tasks"}, tl.TaskArns...)...)
						var td struct {
							Tasks []struct {
								Containers []struct{ Name, Image, ImageDigest string }
							}
						}
						if err == nil && json.Unmarshal(dt, &td) == nil {
							byKey := map[string]*mapImage{}
							var order []string
							for _, t := range td.Tasks {
								for _, c := range t.Containers {
									k := c.Name + "|" + c.Image + "|" + c.ImageDigest
									if byKey[k] == nil {
										_, repo, tag, _ := imageParts(c.Image)
										byKey[k] = &mapImage{Container: c.Name, Image: c.Image, Repo: repo, Tag: tag, Digest: c.ImageDigest}
										order = append(order, k)
									}
									byKey[k].Tasks++
								}
							}
							for _, k := range order {
								x.Images = append(x.Images, *byKey[k])
							}
						} else if err != nil {
							x.Note = "running tasks could not be read: " + inventoryError(err)
						}
					}
				}
				// What was meant to run: the task definition's images, for a service with no running task, or to name the repository.
				if len(x.Images) == 0 && x.TaskDef != "" {
					tdMu.Lock()
					cs, ok := tdCache[x.TaskDef]
					tdMu.Unlock()
					if !ok {
						if o, err := s.aws(ctx, st, "ecs", "describe-task-definition", "--task-definition", x.TaskDef); err == nil {
							var d struct {
								TaskDefinition struct {
									ContainerDefinitions []struct{ Name, Image string }
								}
							}
							if json.Unmarshal(o, &d) == nil {
								for _, c := range d.TaskDefinition.ContainerDefinitions {
									cs = append(cs, struct{ Name, Image string }{c.Name, c.Image})
								}
							}
						}
						tdMu.Lock()
						tdCache[x.TaskDef] = cs
						tdMu.Unlock()
					}
					for _, c := range cs {
						_, repo, tag, _ := imageParts(c.Image)
						x.Images = append(x.Images, mapImage{Container: c.Name, Image: c.Image, Repo: repo, Tag: tag})
					}
					if len(cs) > 0 && x.Running == 0 {
						x.Note = "nothing is running; the images are from its task definition"
					}
				}
			})
		}()
	}
	wg.Wait()

	if byRepo {
		kept := svcs[:0:0]
		for _, x := range svcs {
			for _, im := range x.Images {
				if strings.Contains(strings.ToLower(im.Repo), a.Name) {
					kept = append(kept, x)
					break
				}
			}
		}
		svcs = kept
	}

	// What each tag points to now, for the images that are in ECR.
	type tagKey struct{ repo, tag string }
	tags := map[tagKey]*struct{ digest, pushed string }{}
	droppedTags := 0
	for _, x := range svcs {
		for _, im := range x.Images {
			if host, _, _, _ := imageParts(im.Image); strings.Contains(host, ".dkr.ecr.") && im.Tag != "" {
				if len(tags) >= maxMapTags && tags[tagKey{im.Repo, im.Tag}] == nil {
					droppedTags++
					continue
				}
				tags[tagKey{im.Repo, im.Tag}] = &struct{ digest, pushed string }{}
			}
		}
	}
	for k, v := range tags {
		wg.Add(1)
		go func() {
			defer wg.Done()
			throttle(func() {
				o, err := s.aws(ctx, st, "ecr", "describe-images", "--repository-name", k.repo, "--image-ids", "imageTag="+k.tag)
				if err != nil {
					note("the image the tag %s:%s points to: %s", k.repo, k.tag, inventoryError(err))
					return
				}
				var d struct {
					ImageDetails []struct {
						ImageDigest   string
						ImagePushedAt json.RawMessage
					}
				}
				if json.Unmarshal(o, &d) == nil && len(d.ImageDetails) > 0 {
					v.digest, v.pushed = d.ImageDetails[0].ImageDigest, pushedDate(d.ImageDetails[0].ImagePushedAt)
				}
			})
		}()
	}
	wg.Wait()
	for _, x := range svcs {
		for i := range x.Images {
			if t := tags[tagKey{x.Images[i].Repo, x.Images[i].Tag}]; t != nil {
				x.Images[i].TagDigest, x.Images[i].TagPushed = t.digest, t.pushed
			}
		}
	}
	if droppedTags > 0 {
		more += fmt.Sprintf(" What the tag points to now was read for %d images only; the %d more show no tag line.", maxMapTags, droppedTags)
	}
	sort.Strings(notes)
	return formatServiceMap(a.Account, st.Region, svcs, notes, more), nil
}

// pushedDate reads the push time that the CLI prints as a number (seconds) or a string.
func pushedDate(raw json.RawMessage) string {
	var f float64
	if json.Unmarshal(raw, &f) == nil && f > 0 {
		return time.Unix(int64(f), 0).UTC().Format("2006-01-02")
	}
	var s string
	if json.Unmarshal(raw, &s) == nil && len(s) >= 10 {
		return s[:10]
	}
	return ""
}

func shortDigest(d string) string {
	d = strings.TrimPrefix(d, "sha256:")
	if len(d) > 12 {
		d = d[:12]
	}
	return d
}

func formatServiceMap(account, region string, svcs []*mapService, notes []string, more string) string {
	var b strings.Builder
	clusters := map[string]bool{}
	for _, x := range svcs {
		clusters[x.Cluster] = true
	}
	fmt.Fprintf(&b, "Service map, account %q, region %s: %d services in %d clusters.%s\n", account, region, len(svcs), len(clusters), more)
	last := ""
	for _, x := range svcs {
		if x.Cluster != last {
			fmt.Fprintf(&b, "\ncluster %s\n", x.Cluster)
			last = x.Cluster
		}
		fmt.Fprintf(&b, "  service %s: %s, %d of %d running, task definition %s\n", x.Name, strings.ToLower(x.Status), x.Running, x.Desired, x.TaskDef[strings.LastIndex(x.TaskDef, "/")+1:])
		for _, im := range x.Images {
			fmt.Fprintf(&b, "    container %s: repository %s, tag %s", im.Container, firstOf(im.Repo, "?"), firstOf(im.Tag, "(none)"))
			if im.Digest != "" {
				fmt.Fprintf(&b, ", running digest %s (%d tasks)", shortDigest(im.Digest), im.Tasks)
			}
			b.WriteString("\n")
			if im.TagDigest != "" {
				same := "the same image"
				if im.Digest != "" && im.Digest != im.TagDigest {
					// A multi-platform tag points to a list whose digest is not the digest of the image a task runs.
					same = "a DIFFERENT digest from the one that runs (the tag has probably moved on; a multi-platform image shows a different digest for the same image, so check before calling it stale)"
				}
				fmt.Fprintf(&b, "      the tag %q points to %s now (pushed %s): %s\n", im.Tag, shortDigest(im.TagDigest), firstOf(im.TagPushed, "?"), same)
			}
		}
		if x.Note != "" {
			fmt.Fprintf(&b, "    note: %s\n", x.Note)
		}
	}
	if len(svcs) == 0 {
		b.WriteString("No ECS services matched.\n")
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "could not read: %s\n", n)
	}
	b.WriteString("\nUse these names as they are written: a service, its repository and its cluster belong together here. A tag such as latest is not what runs; the running digest is, so scan or report on the digest.\n")
	return truncate(b.String(), maxLookupResult)
}
