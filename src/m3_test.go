package main

import (
	"path/filepath"
	"testing"
)

// makeRepo creates a bare origin with one commit on main and a primary clone, and registers it in repos.conf.
func makeRepo(t *testing.T, root, name string) string {
	t.Helper()
	bare := filepath.Join(root, name+".git")
	seed := filepath.Join(root, name+"-seed")
	clone := filepath.Join(root, name)
	gitRun(t, root, "init", "--bare", "-b", "main", bare)
	gitRun(t, root, "init", "-b", "main", seed)
	writeFile(t, filepath.Join(seed, "README.md"), "hello\n")
	writeFile(t, filepath.Join(seed, "app", "x.go"), "package app\n")
	gitRun(t, seed, "add", ".")
	gitRun(t, seed, "commit", "-m", "init")
	gitRun(t, seed, "remote", "add", "origin", bare)
	gitRun(t, seed, "push", "origin", "main")
	gitRun(t, root, "clone", bare, clone)
	repos, _ := loadRepos()
	must(t, saveRepos(append(repos, repoEntry{Name: name, Path: clone})))
	return clone
}

func TestFieldsLifecycle(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "2"))
	must(t, runCmd("lane", "new", "one", "--repo", "api", "--area", "app/"))
	must(t, runCmd("lane", "new", "two", "--repo", "api"))
	wantErr(t, runCmd("lane", "new", "three", "--repo", "api"), "all 2 pods are busy")
	wantErr(t, runCmd("lane", "new", "one", "--repo", "api"), "already exists")
	wantErr(t, runCmd("lane", "new", "bad", "--repo", "api", "--model", "3"), "menu pick")

	one, _ := loadLane("one")
	if one.State != "active" || one.PodState != "leased" || one.Branch != "tester/one" || !fileExists(filepath.Join(one.Pod, "README.md")) {
		t.Fatalf("one = %+v", one)
	}

	// a clean lane releases its pod; the slot becomes free again
	must(t, runCmd("lane", "close", "two"))
	two, _ := loadLane("two")
	if two.State != "done" || two.PodState != "released" || !dirEmpty(two.Pod) {
		t.Fatalf("two = %+v", two)
	}

	// an uncommitted file exiles the pod
	writeFile(t, filepath.Join(one.Pod, "new.txt"), "work\n")
	must(t, runCmd("lane", "close", "one"))
	one, _ = loadLane("one")
	if one.PodState != "exile" || one.Problems != "uncommitted changes" || !fileExists(filepath.Join(one.Pod, "new.txt")) {
		t.Fatalf("one = %+v", one)
	}
	must(t, runCmd("sweep"))
	wantErr(t, runCmd("reclaim", "one"), "destroys the work")
	asWorker(t, "x")
	wantErr(t, runCmd("reclaim", "one", "--yes"), "not for workers")
	asHuman(t)
	must(t, runCmd("reclaim", "one", "--yes"))
	one, _ = loadLane("one")
	if one.PodState != "released" || !dirEmpty(one.Pod) {
		t.Fatalf("after reclaim %+v", one)
	}
	clone, _ := repoPath("api")
	if !branchExists(clone, "tester/one") {
		t.Fatal("branch should be kept")
	}
	// the reclaimed slot and the released one are both free again
	must(t, runCmd("lane", "new", "three", "--repo", "api"))
	must(t, runCmd("lane", "new", "four", "--repo", "api"))
}

func TestUnpushedCommitExiles(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "1"))
	must(t, runCmd("lane", "new", "one", "--repo", "api"))
	one, _ := loadLane("one")
	writeFile(t, filepath.Join(one.Pod, "c.txt"), "c\n")
	gitRun(t, one.Pod, "add", ".")
	gitRun(t, one.Pod, "commit", "-m", "local")
	must(t, runCmd("lane", "close", "one"))
	one, _ = loadLane("one")
	if one.PodState != "exile" || one.Problems != "commits not on any remote" {
		t.Fatalf("one = %+v", one)
	}
}

func TestStandingDecisionsDeliveredToNewLane(t *testing.T) {
	root := isolate(t)
	makeRepo(t, root, "api")
	asHuman(t)
	must(t, runCmd("fields", "init", "--count", "1"))
	must(t, runCmd("decide", "Everyone uses UTC"))
	must(t, runCmd("retire", "d-1"))
	must(t, runCmd("decide", "Models live in app/models", "--affects", "app/models/**"))
	must(t, runCmd("lane", "new", "one", "--repo", "api", "--area", "app/"))
	var d1, d2 Decision
	must(t, readRecord("decisions", "d-1", &d1))
	must(t, readRecord("decisions", "d-2", &d2))
	if d1.delivery("one") != nil || d2.delivery("one") == nil {
		t.Fatalf("d1=%+v d2=%+v", d1.Deliveries, d2.Deliveries)
	}
}
