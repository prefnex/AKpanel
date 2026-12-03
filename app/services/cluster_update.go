package services

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"time"

	"goravel/app/services/tasks"
)

// Rolling update of a cluster's servers from the primary.
//
// The primary asks one node at a time (POST /v1/update over mutual TLS) to install the
// release the primary itself runs, and waits until that node runs it and answers before it
// moves on. Database servers of high-availability groups go last, one at a time, and only
// while the other database servers of their groups are online, so a group never loses two
// voters or two database servers at once. A node that fails (and rolls itself back) stops
// the rollout. Afterwards every server runs the same version, which the groups' readiness
// checks require.

const (
	clusterUpdateKind    = "cluster_update"
	clusterUpdateTimeout = 12 * time.Minute
	haSettleAfterUpdate  = 20 * time.Second
)

// handleClusterUpdate is POST /v1/update (a node, asked by the primary).
func handleClusterUpdate(w http.ResponseWriter, r *http.Request) {
	if peerCN(r.TLS) != clusterPrimaryCN || GetClusterConfig().Role != "node" {
		clusterErr(w, 403, "only the primary may ask")
		return
	}
	if r.Method == http.MethodGet {
		st := readUpdateState()
		writeClusterJSON(w, 200, map[string]any{"ok": true, "version": PanelVersion, "busy": currentUpdateTask() != "", "last": st.Last})
		return
	}
	var req struct {
		Tag string `json:"tag"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&req) != nil || !semverRe.MatchString(req.Tag) {
		clusterErr(w, 400, "bad request")
		return
	}
	if req.Tag == PanelVersion {
		writeClusterJSON(w, 200, map[string]any{"ok": true, "already": true})
		return
	}
	id, err := startPanelUpdate(req.Tag, false, "cluster")
	if err != nil {
		clusterErr(w, 409, err.Error())
		return
	}
	writeClusterJSON(w, 200, map[string]any{"ok": true, "task_id": id})
}

// haDatabaseServers maps a server id to the other database servers of its groups.
func haDatabaseServers() map[string][]string {
	out := map[string][]string{}
	for _, g := range readHAGroups() {
		db := uniqueStrings(append(append([]string{}, g.Database.Members...), g.DataServer))
		var clean []string
		for _, id := range db {
			if id != "" {
				clean = append(clean, id)
			}
		}
		for _, id := range clean {
			for _, other := range clean {
				if other != id {
					out[id] = uniqueStrings(append(out[id], other))
				}
			}
			if _, ok := out[id]; !ok {
				out[id] = []string{}
			}
		}
	}
	return out
}

// inHAGroup reports whether a server votes in any high-availability group.
func inHAGroup(id string) bool {
	for _, g := range readHAGroups() {
		for _, m := range append(append(append([]string{}, g.Members...), g.Database.Members...), g.DataServer, g.Witness, g.Storage.Server) {
			if m == id {
				return true
			}
		}
	}
	return false
}

func clusterNodeVersions() []ClusterNodeVersion {
	dbs := haDatabaseServers()
	var out []ClusterNodeVersion
	for _, n := range readClusterNodes() {
		v := ClusterNodeVersion{ID: n.ID, Name: n.Name, Status: n.Status}
		if n.Info != nil {
			v.Version = n.Info.Version
		}
		_, v.Database = dbs[n.ID]
		out = append(out, v)
	}
	return out
}

func runningRollout() string {
	id := readUpdateState().Rollout
	if id == "" {
		return ""
	}
	if t, err := tasks.GetRegistry().Get(id); err == nil && (t.Status == "running" || t.Status == "pending") {
		return id
	}
	return ""
}

// StartClusterRollout updates every node to tag ("" = the version the primary runs).
func StartClusterRollout(tag string) (string, error) {
	if GetClusterConfig().Role != "primary" {
		return "", fmt.Errorf("only the primary server updates the cluster")
	}
	if tag == "" {
		tag = PanelVersion
	}
	if !semverRe.MatchString(tag) {
		return "", fmt.Errorf("this server runs a development build (%s); nodes are updated to released versions only", tag)
	}
	if c, ok := compareReleaseTags(tag, PanelVersion); !ok || c > 0 {
		return "", fmt.Errorf("update this server to %s first", tag)
	}
	updateMu.Lock()
	defer updateMu.Unlock()
	if updateBusy != "" || runningRollout() != "" {
		return "", fmt.Errorf("an update is already running")
	}
	t, err := tasks.GetRegistry().Create(clusterUpdateKind, "Update the cluster servers to "+tag, "Update the cluster servers")
	if err != nil {
		return "", err
	}
	changeUpdateState(func(st *updateState) { st.Rollout = t.ID })
	go runClusterRollout(t.ID, tag)
	return t.ID, nil
}

// resumeClusterRollout fails a rollout the panel restart interrupted (it is not resumed
// blindly: a node may be half-way; the administrator starts it again).
func resumeClusterRollout() {
	id := readUpdateState().Rollout
	if id == "" {
		return
	}
	if t, err := tasks.GetRegistry().Get(id); err == nil && t.Status == "running" {
		_ = tasks.GetRegistry().Fail(id, "the panel restarted during the rollout; start it again", "")
	}
}

func runClusterRollout(taskID, tag string) {
	reg := tasks.GetRegistry()
	say := func(pct int, msg string) { _ = reg.UpdateProgress(taskID, "", pct, msg) }
	PollClusterNodesNow()
	dbs := haDatabaseServers()
	nodes := readClusterNodes()
	// Plain servers first, then database servers of groups; by name within each.
	sort.SliceStable(nodes, func(i, j int) bool {
		_, di := dbs[nodes[i].ID]
		_, dj := dbs[nodes[j].ID]
		if di != dj {
			return !di
		}
		return nodes[i].Name < nodes[j].Name
	})
	var todo []ClusterNode
	for _, n := range nodes {
		if n.Info != nil && n.Info.Version == tag {
			say(-1, fmt.Sprintf("%s already runs %s", n.Name, tag))
			continue
		}
		todo = append(todo, n)
	}
	if len(todo) == 0 {
		_ = reg.Complete(taskID, "Every server runs "+tag)
		return
	}
	say(2, fmt.Sprintf("%d server(s) to update to %s, one at a time", len(todo), tag))
	for i, n := range todo {
		base := 5 + 90*i/len(todo)
		if n.Status != "online" {
			rolloutFail(taskID, tag, n.Name+" is offline", fmt.Sprintf("✗ %s is offline: stopping here", n.Name))
			return
		}
		if peers, isDB := dbs[n.ID]; isDB {
			if bad := offlinePeers(peers); len(bad) > 0 {
				rolloutFail(taskID, tag, fmt.Sprintf("%s: other database servers of its group are offline (%v)", n.Name, bad),
					fmt.Sprintf("✗ Not updating %s while %v are offline: its group would lose its database servers", n.Name, bad))
				return
			}
		}
		say(base, fmt.Sprintf("[%d/%d] %s: installing %s…", i+1, len(todo), n.Name, tag))
		if err := updateOneNode(n, tag, func(m string) { say(-1, n.Name+": "+m) }); err != nil {
			rolloutFail(taskID, tag, n.Name+": "+err.Error(), fmt.Sprintf("✗ %s: %v — stopping the rollout", n.Name, err))
			PollClusterNodesNow()
			return
		}
		say(-1, fmt.Sprintf("✓ %s runs %s", n.Name, tag))
		if inHAGroup(n.ID) && i < len(todo)-1 {
			say(-1, "Letting its high-availability group settle…")
			time.Sleep(haSettleAfterUpdate)
		}
	}
	PollClusterNodesNow()
	_ = reg.Complete(taskID, fmt.Sprintf("✓ Every server runs %s", tag))
	Notify("cluster_update", SevInfo, "Cluster servers updated to "+tag,
		fmt.Sprintf("%d server(s) were updated to %s, one at a time. Every server of the cluster now runs %s.", len(todo), tag, tag))
}

func rolloutFail(taskID, tag, errMsg, line string) {
	_ = tasks.GetRegistry().Fail(taskID, errMsg, line)
	Notify("cluster_update", SevCritical, "Cluster update to "+tag+" stopped",
		fmt.Sprintf("Rolling the cluster servers to %s stopped: %s\n\nServers already updated stay on %s; the rest keep their version. Fix the cause and start it again from Server → AKpanel updates.", tag, errMsg, tag))
}

func offlinePeers(ids []string) []string {
	servers := clusterServers()
	var bad []string
	for _, id := range ids {
		s, ok := servers[id]
		if !ok {
			continue
		}
		if s.Status != "online" || (id != ClusterLocalID && time.Since(time.Unix(s.LastSeen, 0)) > clusterOfflineAge) {
			bad = append(bad, s.Name)
		}
	}
	return bad
}

type nodeUpdateStatus struct {
	Version string        `json:"version"`
	Busy    bool          `json:"busy"`
	Last    *UpdateResult `json:"last"`
}

func updateOneNode(n ClusterNode, tag string, say func(string)) error {
	cn := "node:" + n.ID
	var start struct {
		TaskID  string `json:"task_id"`
		Already bool   `json:"already"`
	}
	if err := clusterCall(cn, n.Address, "POST", "/v1/update", map[string]any{"tag": tag}, &start, 30*time.Second); err != nil {
		return err
	}
	if start.Already {
		return nil
	}
	say("started (task " + start.TaskID + ")")
	deadline := time.Now().Add(clusterUpdateTimeout)
	down := false
	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Second)
		var st nodeUpdateStatus
		if err := clusterCall(cn, n.Address, "GET", "/v1/update", nil, &st, 10*time.Second); err != nil {
			if !down {
				say("restarting…")
				down = true
			}
			continue
		}
		down = false
		if st.Busy {
			continue
		}
		if st.Last != nil && st.Last.TaskID == start.TaskID {
			switch {
			case st.Last.Status == "ok" && st.Version == tag:
				return nil
			case st.Last.Status == "rolled_back":
				return fmt.Errorf("its health check failed and it rolled back to %s: %s", st.Version, st.Last.Error)
			default:
				return fmt.Errorf("update failed: %s", st.Last.Error)
			}
		}
		if st.Version == tag {
			return nil
		}
	}
	log.Printf("⚠️ [AKpanel] cluster update: %s did not finish in time", n.Name)
	return fmt.Errorf("no result after %s", clusterUpdateTimeout)
}
