package tui

import (
	"sort"
	"strings"

	"github.com/FinleyGe/delta-mux/internal/daemon"
)

// GroupMode controls how top-level worktrees are grouped in the sidebar.
type GroupMode int

const (
	GroupByTag GroupMode = iota
	GroupByRepo
)

func (g GroupMode) Label() string {
	if g == GroupByRepo {
		return "Repo"
	}
	return "Tag"
}

// RowKind distinguishes collapsible group headers from worktree nodes.
type RowKind int

const (
	RowGroup RowKind = iota
	RowNode
)

// TreeRow is one flattened visible line item in the sidebar tree.
type TreeRow struct {
	Kind        RowKind
	GroupKey    string
	GroupCount  int
	Collapsed   bool
	ParentIdx   int
	HasChildren bool

	View       daemon.NodeView
	Depth      int
	TreePrefix string
}

// BuildTreeRows produces the Delta-sidebar-inspired collapsible grouped tree.
// Root nodes (and orphans whose parent isn't visible) sit under their Tag or Repo group,
// with forked child worktrees indented directly below their parent.
func BuildTreeRows(nodes []daemon.NodeView, mode GroupMode, collapsed map[string]bool, filter string, showArchived bool) []TreeRow {
	filterLower := strings.ToLower(strings.TrimSpace(filter))

	visibleByID := make(map[string]daemon.NodeView, len(nodes))
	for _, nv := range nodes {
		if !showArchived && nv.Node.Archived {
			continue
		}
		visibleByID[nv.Node.ID] = nv
	}

	childrenMap := make(map[string][]daemon.NodeView)
	for _, nv := range visibleByID {
		if nv.Node.ParentID != "" {
			if _, ok := visibleByID[nv.Node.ParentID]; ok {
				childrenMap[nv.Node.ParentID] = append(childrenMap[nv.Node.ParentID], nv)
			}
		}
	}

	// Determine which nodes match filter (or have a matching descendant).
	includeID := make(map[string]bool, len(visibleByID))
	var matchSubtree func(id string) bool
	matchSubtree = func(id string) bool {
		if res, seen := includeID[id]; seen {
			return res
		}
		nv := visibleByID[id]
		matched := filterLower == "" || nodeMatches(nv, filterLower)
		for _, ch := range childrenMap[id] {
			if matchSubtree(ch.Node.ID) {
				matched = true
			}
		}
		includeID[id] = matched
		return matched
	}

	// Compute activity rank per visible subtree so active tabs & mounted worktrees bubble to the top.
	subtreeRank := make(map[string]int, len(visibleByID))
	var calcSubtreeRank func(id string) int
	calcSubtreeRank = func(id string) int {
		if r, seen := subtreeRank[id]; seen {
			return r
		}
		best := nodeActivityRank(visibleByID[id])
		for _, ch := range childrenMap[id] {
			if !includeID[ch.Node.ID] {
				continue
			}
			if cr := calcSubtreeRank(ch.Node.ID); cr > best {
				best = cr
			}
		}
		subtreeRank[id] = best
		return best
	}

	// Collect top-level roots per group.
	groups := make(map[string][]daemon.NodeView)
	for _, nv := range visibleByID {
		isRoot := nv.Node.ParentID == ""
		if !isRoot {
			if _, ok := visibleByID[nv.Node.ParentID]; !ok {
				isRoot = true
			}
		}
		if !isRoot {
			continue
		}
		if !matchSubtree(nv.Node.ID) {
			continue
		}
		calcSubtreeRank(nv.Node.ID)
		key := groupKeyFor(nv, mode)
		groups[key] = append(groups[key], nv)
	}

	for pid := range childrenMap {
		sortNodeViews(childrenMap[pid], subtreeRank)
	}

	groupRank := make(map[string]int, len(groups))
	groupKeys := make([]string, 0, len(groups))
	for k, roots := range groups {
		groupKeys = append(groupKeys, k)
		best := -2
		for _, r := range roots {
			if sr := subtreeRank[r.Node.ID]; sr > best {
				best = sr
			}
		}
		groupRank[k] = best
	}
	sort.Slice(groupKeys, func(i, j int) bool {
		// Float groups containing active Zellij tabs or mounted worktrees ahead of inactive groups.
		if groupRank[groupKeys[i]] != groupRank[groupKeys[j]] {
			return groupRank[groupKeys[i]] > groupRank[groupKeys[j]]
		}
		// Keep "Untagged" at the bottom among equal-rank groups when grouping by Tag.
		if mode == GroupByTag {
			if groupKeys[i] == "Untagged" && groupKeys[j] != "Untagged" {
				return false
			}
			if groupKeys[j] == "Untagged" && groupKeys[i] != "Untagged" {
				return true
			}
		}
		return strings.ToLower(groupKeys[i]) < strings.ToLower(groupKeys[j])
	})

	var rows []TreeRow
	var appendSubtree func(nv daemon.NodeView, parentIdx, depth int, prefix string)
	appendSubtree = func(nv daemon.NodeView, parentIdx, depth int, prefix string) {
		kids := filterKids(childrenMap[nv.Node.ID], includeID)
		myIdx := len(rows)
		rows = append(rows, TreeRow{
			Kind:        RowNode,
			ParentIdx:   parentIdx,
			HasChildren: len(kids) > 0,
			View:        nv,
			Depth:       depth,
			TreePrefix:  prefix,
		})
		for i, ch := range kids {
			isLast := i == len(kids)-1
			branch := "├─ "
			childIndent := "│  "
			if isLast {
				branch = "└─ "
				childIndent = "   "
			}
			nextPrefix := prefix + branch
			if depth == 0 {
				nextPrefix = branch
				appendSubtreeWithBase(ch, myIdx, depth+1, nextPrefix, childIndent, childrenMap, includeID, &rows)
			} else {
				appendSubtreeWithBase(ch, myIdx, depth+1, nextPrefix, prefix+childIndent, childrenMap, includeID, &rows)
			}
		}
	}

	for _, gk := range groupKeys {
		roots := groups[gk]
		sortNodeViews(roots, subtreeRank)
		totalInGroup := 0
		for _, r := range roots {
			totalInGroup += countIncluded(r.Node.ID, childrenMap, includeID)
		}
		isCollapsed := collapsed[gk] && filterLower == ""
		groupIdx := len(rows)
		rows = append(rows, TreeRow{
			Kind:        RowGroup,
			GroupKey:    gk,
			GroupCount:  totalInGroup,
			Collapsed:   isCollapsed,
			ParentIdx:   -1,
			HasChildren: totalInGroup > 0,
		})
		if isCollapsed {
			continue
		}
		for _, r := range roots {
			appendSubtree(r, groupIdx, 0, "")
		}
	}
	return rows
}

func appendSubtreeWithBase(
	nv daemon.NodeView,
	parentIdx int,
	depth int,
	linePrefix string,
	childBase string,
	childrenMap map[string][]daemon.NodeView,
	includeID map[string]bool,
	rows *[]TreeRow,
) {
	kids := filterKids(childrenMap[nv.Node.ID], includeID)
	myIdx := len(*rows)
	*rows = append(*rows, TreeRow{
		Kind:        RowNode,
		ParentIdx:   parentIdx,
		HasChildren: len(kids) > 0,
		View:        nv,
		Depth:       depth,
		TreePrefix:  linePrefix,
	})
	for i, ch := range kids {
		isLast := i == len(kids)-1
		branch := "├─ "
		nextBase := childBase + "│  "
		if isLast {
			branch = "└─ "
			nextBase = childBase + "   "
		}
		appendSubtreeWithBase(ch, myIdx, depth+1, childBase+branch, nextBase, childrenMap, includeID, rows)
	}
}

// MoveSiblingDown returns the index of the next sibling sharing the same parent as rows[cur],
// or cur if already at the last sibling in this level.
func MoveSiblingDown(rows []TreeRow, cur int) int {
	if cur < 0 || cur >= len(rows) {
		return cur
	}
	parent := rows[cur].ParentIdx
	for i := cur + 1; i < len(rows); i++ {
		if rows[i].ParentIdx == parent {
			return i
		}
		if parent != -1 {
			// Stopped leaving our parent's subtree once we reach another group or a shallower node.
			if rows[i].Kind == RowGroup {
				break
			}
			if rows[cur].Kind == RowNode && rows[i].Depth < rows[cur].Depth {
				break
			}
		}
	}
	return cur
}

// MoveSiblingUp returns the index of the previous sibling sharing the same parent as rows[cur],
// or cur if already at the first sibling in this level.
func MoveSiblingUp(rows []TreeRow, cur int) int {
	if cur < 0 || cur >= len(rows) {
		return cur
	}
	parent := rows[cur].ParentIdx
	for i := cur - 1; i >= 0; i-- {
		if rows[i].ParentIdx == parent {
			return i
		}
		if i == parent {
			break
		}
	}
	return cur
}

// FirstChildIndex returns the index of the first direct visible child of rows[cur].
func FirstChildIndex(rows []TreeRow, cur int) (int, bool) {
	if cur < 0 || cur >= len(rows) {
		return cur, false
	}
	for i := cur + 1; i < len(rows); i++ {
		if rows[i].ParentIdx == cur {
			return i, true
		}
		if rows[i].Kind == RowGroup {
			break
		}
		if rows[cur].Kind == RowNode && rows[i].Depth <= rows[cur].Depth {
			break
		}
	}
	return cur, false
}

// ParentIndex returns the index of the parent row of rows[cur], if any.
func ParentIndex(rows []TreeRow, cur int) (int, bool) {
	if cur < 0 || cur >= len(rows) {
		return cur, false
	}
	p := rows[cur].ParentIdx
	if p >= 0 && p < len(rows) {
		return p, true
	}
	return cur, false
}

func filterKids(kids []daemon.NodeView, includeID map[string]bool) []daemon.NodeView {
	out := make([]daemon.NodeView, 0, len(kids))
	for _, k := range kids {
		if includeID[k.Node.ID] {
			out = append(out, k)
		}
	}
	return out
}

func countIncluded(id string, childrenMap map[string][]daemon.NodeView, includeID map[string]bool) int {
	if !includeID[id] {
		return 0
	}
	n := 1
	for _, ch := range childrenMap[id] {
		n += countIncluded(ch.Node.ID, childrenMap, includeID)
	}
	return n
}

func groupKeyFor(nv daemon.NodeView, mode GroupMode) string {
	if mode == GroupByRepo {
		if strings.TrimSpace(nv.Node.RepoName) != "" {
			return nv.Node.RepoName
		}
		return "Other"
	}
	if strings.TrimSpace(nv.Node.Tag) != "" {
		return nv.Node.Tag
	}
	return "Untagged"
}

func nodeMatches(nv daemon.NodeView, q string) bool {
	if strings.Contains(strings.ToLower(nv.Node.Name), q) ||
		strings.Contains(strings.ToLower(nv.Node.RepoName), q) ||
		strings.Contains(strings.ToLower(nv.Node.Tag), q) ||
		strings.Contains(strings.ToLower(nv.Node.ThreadID), q) ||
		strings.Contains(strings.ToLower(nv.Node.ID), q) {
		return true
	}
	for _, r := range nv.Node.RepoNames() {
		if strings.Contains(strings.ToLower(r), q) {
			return true
		}
	}
	return false
}

func nodeActivityRank(nv daemon.NodeView) int {
	if nv.Node.Archived {
		return -1
	}
	if nv.TabOpen {
		return 3
	}
	if nv.Mounted {
		return 2
	}
	if nv.MountError != "" {
		return 1
	}
	return 0
}

func sortNodeViews(list []daemon.NodeView, subtreeRank map[string]int) {
	sort.Slice(list, func(i, j int) bool {
		ri := subtreeRank[list[i].Node.ID]
		rj := subtreeRank[list[j].Node.ID]
		if ri != rj {
			return ri > rj
		}
		di := nodeActivityRank(list[i])
		dj := nodeActivityRank(list[j])
		if di != dj {
			return di > dj
		}
		if list[i].Node.CreatedAt.Equal(list[j].Node.CreatedAt) {
			return list[i].Node.ID < list[j].Node.ID
		}
		return list[i].Node.CreatedAt.After(list[j].Node.CreatedAt)
	})
}
