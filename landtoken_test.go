package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Agenten haben oft Tokens, die auf ein Repo beschränkt sind: saga land muss für sie
// das Ergebnis zeigen (vorher „Antwort nicht lesbar“, weil /api/landings gesperrt war),
// ohne dass sie Landungen fremder Repos lesen können.
func TestSagaLandMitRepoToken(t *testing.T) {
	s, ts, work := setup(t)
	defer fakeRunner(t, ts.URL, 0)()
	agent := tokenDazu(t, s, tokenEintrag{Name: "agent-r", Rollen: []string{"write"}, Repos: []string{"probe"}, Maschine: true})
	commitFile(t, work, ".saga.yml", gruen, "Start")
	git(t, work, "push", "-q", ts.URL+"/git/probe.git", "main")
	git(t, work, "remote", "add", "saga", ts.URL+"/git/probe.git")
	git(t, work, "checkout", "-q", "-b", "agent/x")
	commitFile(t, work, "x.txt", "x\n", "x")
	git(t, work, "push", "-q", "saga", "agent/x")

	c := exec.Command(os.Args[0])
	c.Dir = work
	c.Env = append(os.Environ(), "SAGA_TEST_LAND=1", "SAGA_TEST_ARGS=-server "+ts.URL+" -timeout 20 agent/x", "SAGA_TOKEN="+agent)
	out, _ := c.CombinedOutput()
	if code := c.ProcessState.ExitCode(); code != 0 || !strings.Contains(string(out), "landed") {
		t.Fatalf("saga land with repo token: exit %d\n%s", code, out)
	}

	// Die Landung gehört zu probe: unter einem anderen Repo gibt es sie nicht, und das
	// beschränkte Token kommt an fremde Repos ohnehin nicht heran.
	var id string
	s.mu.Lock()
	for _, l := range s.landings {
		if l.Repo == "probe" && l.Branch == "agent/x" {
			id = l.ID
		}
	}
	s.mu.Unlock()
	for url, want := range map[string]int{
		"/api/repos/probe/landings/" + id + "/wait?timeout=0": 200,
		"/api/repos/fremd/landings/" + id + "/wait?timeout=0": 403,
		"/api/landings/" + id + "/wait?timeout=0":             403,
	} {
		if c := status(t, ohneToken, "GET", ts.URL+url, agent, ""); c != want {
			t.Errorf("%s with repo token: %d instead of %d", url, c, want)
		}
	}
	if c := status(t, ohneToken, "GET", ts.URL+"/api/repos/anderes/landings/"+id+"/wait?timeout=0", testToken, ""); c != 404 {
		t.Errorf("landing under the wrong repo: %d instead of 404", c)
	}
}
