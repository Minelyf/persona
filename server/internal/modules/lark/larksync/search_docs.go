package larksync

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/larksyncwire"
)

// Document and minutes search bounds.
const (
	docSearchPageSize   = 20  // the platform's most per page
	docSearchPagesMost  = 200 // pages per run in the first complete pass (each slice continues next run)
	docSearchIncPages   = 10  // pages per run once the first pass is done: the newest edits only
	sharedFolderDepth   = 2   // how far a folder search found is walked (its own walk, under driveDepthMost)
	minuteSearchPage    = 30  // the platform's most per page
	minuteSearchPages   = 100 // pages per run
	minuteSearchOverlap = 24 * time.Hour
)

// docSearchSlices are the first pass's searches, one document kind at a time so no single result list is cut short;
// later passes search every kind at once, newest edits first. A slice is "doc:<TYPE>" (doc_filter) or "wiki".
var docSearchSlices = []string{"doc:DOCX", "doc:DOC", "doc:SHEET", "doc:BITABLE", "doc:MINDNOTE", "doc:SLIDES", "doc:FILE", "doc:FOLDER", "wiki"}

// docSearchProgress is the docs_search cursor: how far the first complete pass got (Slice, Page) and, once it is
// Done, the newest edit seen, where the next pass stops.
type docSearchProgress struct {
	Done   bool   `json:"done,omitempty"`
	Slice  int    `json:"slice,omitempty"`
	Page   string `json:"page,omitempty"`
	Newest int64  `json:"newest,omitempty"`
}

// searchUnit is one result of search/v2/doc_wiki/search.
type searchUnit struct {
	EntityType string          `json:"entity_type"` // DOC | WIKI
	Title      string          `json:"title"`
	TitleHL    string          `json:"title_highlighted"`
	Meta       json.RawMessage `json:"result_meta"`
}

// searchMeta is what a result says of its document; times may be seconds, milliseconds or text.
type searchMeta struct {
	Token      string          `json:"token"`
	ObjToken   string          `json:"obj_token"`
	DocTypes   string          `json:"doc_types"`
	URL        string          `json:"url"`
	UpdateTime json.RawMessage `json:"update_time"`
	EditTime   json.RawMessage `json:"edit_time"`
}

// readDocSearch finds every document the owner can read through document search, the documents shared with them
// included (Drive lists only the owner's own space): each is read like a listed one, keyed by its obj_token, so a
// document already in the knowledge base (through a message link, the Drive or the wiki) only gains this source. A
// folder found is walked. The first pass searches every kind through to the end, across runs (its progress is the
// cursor); later passes read the newest edits until they reach what the last pass saw. A failed search keeps the
// cursor where it was.
func (r *run) readDocSearch(ctx context.Context) error {
	const resource = larksyncwire.ResDocSearch
	var prog docSearchProgress
	if raw := r.cursors[resource]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &prog)
	}
	save := func(p docSearchProgress) {
		raw, _ := json.Marshal(p)
		r.moveCursor(resource, string(raw))
	}
	if !prog.Done {
		next := prog
		for pages := 0; next.Slice < len(docSearchSlices); {
			if r.overBudget() || pages >= docSearchPagesMost {
				r.partial = true
				save(next)
				return nil
			}
			units, more, tok, err := r.searchDocs(ctx, docSearchSlices[next.Slice], next.Page)
			if err != nil {
				return r.settle(ctx, resource, err)
			}
			pages++
			newest, err := r.searchHits(ctx, units)
			if err != nil {
				return r.settle(ctx, resource, err)
			}
			if r.overBudget() {
				r.partial = true // this page is read again next run: what it read already costs nothing then
				save(next)
				return nil
			}
			next.Newest = max(next.Newest, newest)
			if more && tok != "" {
				next.Page = tok
				continue
			}
			next.Slice, next.Page = next.Slice+1, ""
		}
		next.Done, next.Slice, next.Page = true, 0, ""
		next.Newest = walkCursor(next.Newest, 0, r.start)
		save(next)
		return nil
	}
	floor := prog.Newest - int64(editOverlap/time.Second)
	newest, page := prog.Newest, ""
	for range docSearchIncPages {
		if r.overBudget() {
			r.partial = true
			return nil // the cursor stays: the next pass reads from the newest again
		}
		units, more, tok, err := r.searchDocs(ctx, "", page)
		if err != nil {
			return r.settle(ctx, resource, err)
		}
		seen, err := r.searchHits(ctx, units)
		if err != nil {
			return r.settle(ctx, resource, err)
		}
		newest = max(newest, seen)
		if !more || tok == "" || oldestOf(units) < floor {
			break
		}
		page = tok
	}
	save(docSearchProgress{Done: true, Newest: newest})
	return nil
}

// searchDocs asks for one page of documents: of slice ("doc:<TYPE>" or "wiki"), or of every kind ("") newest edits
// first. The query is empty: the filters alone list what the owner can read.
func (r *run) searchDocs(ctx context.Context, slice, pageTok string) ([]searchUnit, bool, string, error) {
	body := map[string]any{"query": "", "page_size": docSearchPageSize}
	if pageTok != "" {
		body["page_token"] = pageTok
	}
	sorted := map[string]any{"sort_type": "EDIT_TIME"}
	switch {
	case slice == "":
		body["doc_filter"] = sorted
		body["wiki_filter"] = map[string]any{"sort_type": "EDIT_TIME"}
	case slice == "wiki":
		body["wiki_filter"] = sorted
	default:
		sorted["doc_types"] = []string{strings.TrimPrefix(slice, "doc:")}
		body["doc_filter"] = sorted
	}
	var data struct {
		page
		ResUnits []searchUnit `json:"res_units"`
	}
	err := r.sess.getJSON(ctx, request{family: famDocSearch, op: "search documents", method: "POST", path: "/open-apis/search/v2/doc_wiki/search", body: body}, &data)
	return data.ResUnits, data.HasMore, data.PageToken, err
}

// searchHits reads the documents of one page of results and says the newest edit among them.
func (r *run) searchHits(ctx context.Context, units []searchUnit) (int64, error) {
	const resource, entry = larksyncwire.ResDocSearch, larksyncwire.EntryDocSearch
	var newest int64
	for _, u := range units {
		if r.overBudget() {
			return newest, nil
		}
		var m searchMeta
		_ = json.Unmarshal(u.Meta, &m)
		edited := looseUnix(m.UpdateTime)
		if edited == 0 {
			edited = looseUnix(m.EditTime)
		}
		newest = max(newest, edited)
		title := strings.NewReplacer("<h>", "", "</h>", "").Replace(cmpString(u.TitleHL, u.Title))
		r.learnWebHost(m.URL)
		typ, token := strings.ToLower(m.DocTypes), cmpString(m.ObjToken, m.Token)
		lt, lk, linked := docLinkFromURL(m.URL)
		switch {
		case linked && lt == "wiki":
			typ, token = "wiki", lk // a wiki node: resolved to the document it holds
		case linked && (typ == "" || token == ""):
			typ, token = cmpString(typ, lt), cmpString(token, lk)
		case strings.EqualFold(u.EntityType, "WIKI") && m.ObjToken == "":
			typ = "wiki"
		}
		if token == "" {
			continue
		}
		var err error
		switch {
		case typ == "minutes":
			r.leads = append(r.leads, minuteLead{token: token, url: m.URL, resource: resource, entry: entry})
		case typ == "folder":
			err = r.walkSharedFolder(ctx, token)
		case typ == "wiki":
			err = r.searchWikiHit(ctx, token, m.URL, title)
		case docType(typ):
			err = r.consider(ctx, resource, entry, docCandidate{objToken: token, objType: typ, title: title, url: m.URL, edited: edited})
		}
		if err != nil {
			return newest, err
		}
	}
	return newest, nil
}

// walkSharedFolder reads a folder search found (shared with the owner, often): everything in it, however old, a
// document already held at its revision costing only the index's answer. A folder the owner may see but not list
// (code 1061004 and the like) is passed over: the documents in it they can read are search hits of their own, and
// one such folder must not fail the whole search every run.
func (r *run) walkSharedFolder(ctx context.Context, folder string) error {
	w := &driveWalk{resource: larksyncwire.ResDocSearch, entry: larksyncwire.EntryDocSearch}
	if err := r.walkFolder(ctx, w, folder, driveDepthMost-sharedFolderDepth+1); err != nil && passing(err) {
		return err
	}
	return nil
}

// searchWikiHit reads the document behind a wiki node search found: the node is resolved to its obj_token (one call,
// cached for the run), so it is the same document the wiki walk or a message link reads.
func (r *run) searchWikiHit(ctx context.Context, node, u, title string) error {
	const resource, entry = larksyncwire.ResDocSearch, larksyncwire.EntryDocSearch
	info, ok := r.wikiNodes[node]
	if !ok {
		var data struct {
			Node struct {
				ObjToken    string `json:"obj_token"`
				ObjType     string `json:"obj_type"`
				Title       string `json:"title"`
				ObjEditTime string `json:"obj_edit_time"`
			} `json:"node"`
		}
		err := r.sess.getJSON(ctx, request{family: famWiki, op: "get wiki node", path: "/open-apis/wiki/v2/spaces/get_node", query: map[string]string{"token": node}}, &data)
		if err != nil {
			if passing(err) {
				return err
			}
			r.recordUnreadableDoc(resource, entry, node, "wiki", node, u, unreadableReason(err))
			return nil
		}
		info = wikiNodeInfo{objToken: data.Node.ObjToken, objType: strings.ToLower(data.Node.ObjType), title: data.Node.Title, edited: parseUnix(data.Node.ObjEditTime)}
		r.wikiNodes[node] = info
	}
	switch {
	case info.objToken == "":
		return nil
	case info.objType == "minutes":
		r.leads = append(r.leads, minuteLead{token: info.objToken, url: u, resource: resource, entry: entry})
		return nil
	case !docType(info.objType):
		return nil
	}
	if u == "" {
		u = r.wikiURL(node)
	}
	return r.consider(ctx, resource, entry, docCandidate{objToken: info.objToken, objType: info.objType, title: cmpString(info.title, title), url: u, alias: node, edited: info.edited})
}

// oldestOf is the oldest known edit among units (0 when none says).
func oldestOf(units []searchUnit) int64 {
	var oldest int64
	for _, u := range units {
		var m searchMeta
		_ = json.Unmarshal(u.Meta, &m)
		e := looseUnix(m.UpdateTime)
		if e == 0 {
			e = looseUnix(m.EditTime)
		}
		if e > 0 && (oldest == 0 || e < oldest) {
			oldest = e
		}
	}
	return oldest
}

// looseUnix reads a time a search result gives as a number or text, in seconds or milliseconds; 0 when it cannot.
func looseUnix(raw json.RawMessage) int64 {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" || s == "null" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		if t, terr := time.Parse(time.RFC3339, s); terr == nil {
			return t.Unix()
		}
		return 0
	}
	if v > 1e11 {
		v /= 1000
	}
	return v
}

// minuteSearchProgress is the minutes_search cursor: the pass under way (Phase 0 the minutes the owner owns, 1 the
// ones they took part in; Page within it) and Since, the creation time the last complete pass started from (0: the
// first pass, every minute however old).
type minuteSearchProgress struct {
	Phase int    `json:"phase,omitempty"`
	Page  string `json:"page,omitempty"`
	Since int64  `json:"since,omitempty"`
	Done  bool   `json:"done,omitempty"`
	// Started is when the pass under way began: the next pass's Since once it completes.
	Started int64 `json:"started,omitempty"`
}

// readMinuteSearch lists the minutes the owner owns or took part in (minutes search, newest first) and reads each
// with its transcript, keyed by its token like a linked one. The first pass lists them all, across runs; later passes
// list what was made since the last pass began, less a day. A minute the owner cannot read is kept as its link and
// the reason (readMinute). A failed listing keeps the cursor where it was.
func (r *run) readMinuteSearch(ctx context.Context) error {
	const resource = larksyncwire.ResMinuteSearch
	if r.owner == "" {
		return nil
	}
	var prog minuteSearchProgress
	if raw := r.cursors[resource]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &prog)
	}
	if prog.Done {
		prog = minuteSearchProgress{Since: prog.Since}
	}
	if prog.Started == 0 {
		prog.Started = r.start.Unix()
	}
	save := func(p minuteSearchProgress) {
		raw, _ := json.Marshal(p)
		r.moveCursor(resource, string(raw))
	}
	for pages := 0; prog.Phase < 2; {
		if r.overBudget() || pages >= minuteSearchPages {
			r.partial = true
			save(prog)
			return nil
		}
		items, more, tok, err := r.searchMinutes(ctx, prog)
		if err != nil {
			return r.settle(ctx, resource, err)
		}
		pages++
		keys := make([]string, 0, len(items))
		for _, it := range items {
			keys = append(keys, larksyncwire.KeyMinute+it.token)
		}
		if err := r.lookup(ctx, keys...); err != nil {
			return r.settle(ctx, resource, err)
		}
		for i, it := range items {
			if r.overBudget() {
				r.partial = true
				save(prog) // this page again next run; what it read is held by then
				return nil
			}
			if err := r.readMinute(ctx, resource, keys[i], minuteLead{token: it.token, url: it.url, resource: resource, entry: larksyncwire.EntryMinuteSearch}); err != nil {
				return r.settle(ctx, resource, err)
			}
		}
		if more && tok != "" {
			prog.Page = tok
			continue
		}
		prog.Phase, prog.Page = prog.Phase+1, ""
	}
	save(minuteSearchProgress{Done: true, Since: prog.Started})
	return nil
}

type minuteHit struct{ token, url string }

// searchMinutes asks for one page of the pass prog is in.
func (r *run) searchMinutes(ctx context.Context, prog minuteSearchProgress) ([]minuteHit, bool, string, error) {
	filter := map[string]any{}
	if prog.Phase == 0 {
		filter["owner_ids"] = []string{r.owner}
	} else {
		filter["participant_ids"] = []string{r.owner}
	}
	if prog.Since > 0 {
		filter["create_time"] = map[string]string{"start_time": time.Unix(prog.Since, 0).Add(-minuteSearchOverlap).UTC().Format(time.RFC3339)}
	}
	q := map[string]string{"page_size": strconv.Itoa(minuteSearchPage), "user_id_type": "open_id"}
	if prog.Page != "" {
		q["page_token"] = prog.Page
	}
	var data struct {
		page
		Items []struct {
			Token    string `json:"token"`
			MetaData struct {
				AppLink string `json:"app_link"`
			} `json:"meta_data"`
		} `json:"items"`
	}
	err := r.sess.getJSON(ctx, request{family: famMinuteSearch, op: "search minutes", method: "POST", path: "/open-apis/minutes/v1/minutes/search", query: q,
		body: map[string]any{"filter": filter, "sorter": "create_time_desc"}}, &data)
	var hits []minuteHit
	for _, it := range data.Items {
		if it.Token != "" {
			hits = append(hits, minuteHit{token: it.Token, url: it.MetaData.AppLink})
		}
	}
	return hits, data.HasMore, data.PageToken, err
}
