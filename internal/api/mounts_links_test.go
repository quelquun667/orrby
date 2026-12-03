//go:build linux

package api

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/space"
)

// namesAs lists target as the holder of c: name -> node id.
func (m *mountEnv) namesAs(c *http.Cookie, target string) map[string]string {
	m.t.Helper()
	m.clock = m.clock.Add(rescanGap + time.Second) // past the gap of listScans
	rec := m.do(http.MethodGet, target, nil, withCookie(c))
	wantStatus(m.t, rec, http.StatusOK)
	out := map[string]string{}
	for _, ch := range decodeAs[listed](m.t, rec).Children {
		out[ch.Name] = ch.ID
	}
	return out
}

// TestMountedLinkNeverGivesARestrictedFile (#329): on the real manager and
// scanner, a link in Commun (open to Bob) to a file of RH/Paie (closed to
// him) gives him that file by no route: not the listing, the download, the
// zip of Commun, nor a share link on Commun (its listing, downloads, zip).
// A file of Commun swapped for such a link after the scan is not read
// through it either.
func TestMountedLinkNeverGivesARestrictedFile(t *testing.T) {
	const secret = "secret payroll"
	m, mgr := realEnv(t, withVault(t))
	bobID := m.createUser(m.adminC, "bob", false)
	bobC := sessionCookieOf(t, m.login("bob", userPassword, false))
	m.write("ent/Commun/note.txt", "hello")
	m.write("ent/RH/Paie/salaires.txt", secret)
	ent := filepath.Join(m.mounts, "ent")
	if err := os.Symlink("../RH/Paie/salaires.txt", filepath.Join(ent, "Commun/x.txt")); err != nil {
		t.Fatal(err)
	}
	rec := m.do(http.MethodPost, mountsPath, map[string]any{"path": ent,
		"access": []any{map[string]any{"userId": bobID, "level": "read"}}}, withCookie(m.adminC))
	wantStatus(t, rec, http.StatusCreated)
	id := decodeAs[mountResponse](t, rec).Mount.ID
	// Full on the whole space, so that he may share Commun.
	m.exec(`UPDATE acl_entries SET level = 'full' WHERE space_id = ? AND principal_type = 'user' AND principal_id = ?`, id, bobID)
	waitState(t, mgr, id, space.StateReady)

	root := m.listNames(spacePath(id))
	commun, rh := root["Commun"], root["RH"]
	if commun == "" || rh == "" {
		t.Fatalf("the root lists %v", root)
	}
	// RH is closed to Bob: its inheritance is cut and he has no entry there.
	m.exec(`UPDATE nodes SET inherit_acl = 0 WHERE id = ?`, rh)
	paie := m.listNames("/api/v1/nodes/" + rh + "/children")["Paie"]
	payslip := m.listNames("/api/v1/nodes/" + paie + "/children")["salaires.txt"]
	if payslip == "" {
		t.Fatal("RH/Paie/salaires.txt not indexed")
	}
	if rec := m.do(http.MethodGet, "/api/v1/nodes/"+payslip+"/download", nil, withCookie(bobC)); rec.Code == http.StatusOK {
		t.Fatalf("the set-up is wrong: Bob downloads RH/Paie/salaires.txt (%d)", rec.Code)
	}

	// The listing of Commun: the link is not there, for Bob nor the admin.
	inCommun := m.namesAs(bobC, "/api/v1/nodes/"+commun+"/children")
	if _, ok := inCommun["x.txt"]; ok || inCommun["note.txt"] == "" {
		t.Errorf("Commun lists %v; want note.txt and no x.txt", inCommun)
	}
	if _, ok := m.listNames("/api/v1/nodes/" + commun + "/children")["x.txt"]; ok {
		t.Error("Commun lists x.txt to the admin")
	}
	// No node of Commun downloads the file of RH/Paie.
	for name, node := range inCommun {
		rec := m.do(http.MethodGet, "/api/v1/nodes/"+node+"/download", nil, withCookie(bobC))
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("Bob downloads %s and gets the file of RH/Paie", name)
		}
	}
	// The zip of Commun.
	got := readZip(t, m.zipFetch(bobC, commun))
	if zipNames(got) != "Commun/,Commun/note.txt" {
		t.Errorf("zip of Commun = %s; want Commun/ and Commun/note.txt", zipNames(got))
	}
	for name, body := range got {
		if strings.Contains(body, secret) {
			t.Errorf("zip of Commun: %s holds the file of RH/Paie", name)
		}
	}
	// A share link on Commun: its listing, downloads and zip.
	rec = m.do(http.MethodPost, "/api/v1/links", map[string]any{"kind": "share", "nodeId": commun}, withCookie(bobC))
	wantStatus(t, rec, http.StatusCreated)
	link := decodeAs[createdLink](t, rec).URL
	pub := "/api/v1/public/" + link[strings.LastIndex(link, "/s/")+3:]
	rec = m.do(http.MethodGet, pub+"/children", nil)
	wantStatus(t, rec, http.StatusOK)
	shared := map[string]string{}
	for _, it := range decodeAs[struct {
		Items []publicItemJSON `json:"items"`
	}](t, rec).Items {
		shared[it.Name] = it.ID
	}
	if _, ok := shared["x.txt"]; ok || shared["note.txt"] == "" {
		t.Errorf("the share link lists %v; want note.txt and no x.txt", shared)
	}
	for name, node := range shared {
		if rec := m.do(http.MethodGet, pub+"/download?node="+node, nil); strings.Contains(rec.Body.String(), secret) {
			t.Errorf("the share link downloads %s and gives the file of RH/Paie", name)
		}
	}
	pubZip := readZip(t, m.do(http.MethodGet, pub+"/zip", nil))
	if names := zipNames(pubZip); !strings.Contains(names, "note.txt") || strings.Contains(names, "x.txt") {
		t.Errorf("zip of the share link = %s; want note.txt and no x.txt", names)
	}
	for name, body := range pubZip {
		if strings.Contains(body, secret) {
			t.Errorf("zip of the share link: %s holds the file of RH/Paie", name)
		}
	}

	// Commun/note.txt swapped for a link after the scan: its node gives
	// nothing, signed in or through the share link.
	note := inCommun["note.txt"]
	if err := os.Remove(filepath.Join(ent, "Commun/note.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../RH/Paie/salaires.txt", filepath.Join(ent, "Commun/note.txt")); err != nil {
		t.Fatal(err)
	}
	rec = m.do(http.MethodGet, "/api/v1/nodes/"+note+"/download", nil, withCookie(bobC))
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Errorf("the swapped note.txt downloads: %d %q", rec.Code, rec.Body.String())
	}
	rec = m.do(http.MethodGet, pub+"/download?node="+note, nil)
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Errorf("the swapped note.txt downloads through the share link: %d %q", rec.Code, rec.Body.String())
	}
}
