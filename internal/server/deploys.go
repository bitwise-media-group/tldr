// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/bitwise-media-group/tldr/internal/site"
)

// deploysPrefix and deploysSuffix bracket a site's deploy listing:
// /_/sites/<site>/deploys.json, the directory's History drawer.
const (
	deploysPrefix = "/_/sites/"
	deploysSuffix = "/deploys.json"
)

// deploysName returns the site a deploys.json path names, and whether p is
// one.
func deploysName(p string) (string, bool) {
	if !strings.HasPrefix(p, deploysPrefix) || !strings.HasSuffix(p, deploysSuffix) {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(p, deploysPrefix), deploysSuffix)
	return name, site.ValidName(name) == nil
}

// isAPI reports whether p answers with JSON, so a request without a session
// gets a 401 rather than a sign-in redirect.
func isAPI(p string) bool {
	if p == sitesPath {
		return true
	}
	_, ok := deploysName(p)
	return ok
}

// Deploy is one deploy as deploys.json lists it.
type Deploy struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	// State is where the deploy stands with cleanup, newest first:
	//   partial  newer than the live deploy and never pointed at: an upload
	//            in flight, or one that failed
	//   live     the deploy site.json points at
	//   kept     one of the newest --cleanup-keep beside the live one
	//   gone     past them: the next cleanup deletes it
	//   older    a rollback target, when the server isn't told --cleanup-keep
	State string `json:"state"`
	// Rollback marks a deploy site.json could be pointed back at.
	Rollback bool `json:"rollback,omitempty"`
}

// deployList is the body of deploys.json.
type deployList struct {
	Site    string     `json:"site"`
	Live    string     `json:"live"`
	Keep    int        `json:"keep"`
	Deploys []Deploy   `json:"deploys"`
	Pointer *site.Meta `json:"pointer"`
	// PointerKey and Rollback name site.json in the bucket and the commands
	// that point it at another deploy ({deploy} stands for its id); empty
	// when the server doesn't know the bucket's URL.
	PointerKey string `json:"pointer_key,omitempty"`
	Rollback   string `json:"rollback,omitempty"`
}

func (s *Server) serveDeploys(w http.ResponseWriter, r *http.Request, name string) {
	meta, err := s.cache.get(r.Context(), name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if meta == nil {
		w.Header().Set("Cache-Control", "private, no-cache")
		http.Error(w, "no such site", http.StatusNotFound)
		return
	}
	ids, err := site.ListDeploys(r.Context(), s.bucket, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := deployList{
		Site: name, Live: meta.Deploy, Keep: s.keep, Pointer: meta, Deploys: classify(ids, meta.Deploy, s.keep),
	}
	if s.bucketName != "" {
		out.PointerKey = s.bucketName + "/" + site.MetaKey(name)
		out.Rollback = rollbackCommand(s.bucketName, out.PointerKey)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Method == http.MethodHead {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

// classify orders ids newest first and marks each as cleanup will treat it
// (see package cleanup): the live deploy and the newest keep others survive.
// keep < 0 means the server wasn't told, so nothing is predicted.
func classify(ids []string, live string, keep int) []Deploy {
	sort.Sort(sort.Reverse(sort.StringSlice(ids)))
	out := make([]Deploy, 0, len(ids))
	kept := 0
	seenLive := false
	for _, id := range ids {
		t, _ := site.DeployTime(id)
		d := Deploy{ID: id, Time: t}
		switch {
		case id == live:
			d.State = "live"
			seenLive = true
		case !seenLive:
			d.State = "partial"
			kept++
		case keep < 0:
			d.State, d.Rollback = "older", true
		case kept < keep:
			d.State, d.Rollback = "kept", true
			kept++
		default:
			d.State, d.Rollback = "gone", true
		}
		out = append(out, d)
	}
	return out
}

// rollbackCommand writes out how to point site.json at {deploy} with the
// bucket's own CLI. tldr never moves a pointer itself.
func rollbackCommand(bucket, key string) string {
	set := `jq '.deploy = "{deploy}"'`
	switch {
	case strings.HasPrefix(bucket, "gs://"):
		return "gcloud storage cat " + key + " \\\n  | " + set + " > site.json\ngcloud storage cp site.json " + key
	case strings.HasPrefix(bucket, "s3://"):
		return "aws s3 cp " + key + " - \\\n  | " + set + " > site.json\naws s3 cp site.json " + key
	case strings.HasPrefix(bucket, "file://"):
		path := strings.TrimPrefix(key, "file://")
		return set + " " + path + " > site.json && mv site.json " + path
	}
	return ""
}
