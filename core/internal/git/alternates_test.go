package git

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"fullstackedorg/fullstacked/internal/gittest"
)

// Alternates that lead back to a repository they come from: go-git goes around
// until a stack overflow, which ends the app and not only the project.
func TestAlternatesCycle(t *testing.T) {
	missing := strings.Repeat("1", 40)
	for name, prepare := range map[string]func(o *outsideTest, dotGit string){
		"itself": func(o *outsideTest, dotGit string) {
			o.write(filepath.Join(dotGit, alternatesFile), "/objects\n")
		},
		"itself absolute": func(o *outsideTest, dotGit string) {
			o.write(filepath.Join(dotGit, alternatesFile), filepath.Join(dotGit, "objects")+"\n")
		},
		"itself through a link": func(o *outsideTest, dotGit string) {
			o.link(dotGit, filepath.Join(dotGit, "again"))
			o.write(filepath.Join(dotGit, alternatesFile), "/again/objects\n/objects\n")
		},
		"several repositories": func(o *outsideTest, dotGit string) {
			for _, name := range []string{"b", "c"} {
				gittest.Run(o.t, o.root, "init", "--bare", name+".git")
			}
			next := map[string]string{"work/.git": "b.git", "b.git": "c.git", "c.git": "work/.git"}
			for from, to := range next {
				o.link(filepath.Join(o.root, to), filepath.Join(o.root, from, "next"))
				o.write(filepath.Join(o.root, from, alternatesFile), "/next/objects\n")
			}
		},
	} {
		// the CLI's own git too: it isn't confined, but opens what others made
		// (no comma in the names: they are in the folder, and split mklink's arguments)
		for _, host := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s host %v", name, host), func(t *testing.T) {
				o := newOutsideTest(t)
				o.ctx.Host = host
				dotGit := filepath.Join(o.root, "work", ".git")
				main := filepath.Join(dotGit, "refs", "heads", "main")
				head := readTestFile(t, main)
				prepare(o, dotGit)

				if commits := o.works("log", Log, "work", 10.0); !strings.Contains(fmt.Sprint(commits), "OWN") {
					t.Errorf("log: %v", commits)
				}
				o.works("status", Status, "work")
				o.works("clone", Clone, filepath.Join(o.root, "work"), "clone")

				o.write(main, missing+"\n")
				if commits, err := o.call(Log, "work", 10.0); err == nil {
					t.Errorf("log of a missing commit: %v", commits)
				}
				if _, err := o.call(Clone, filepath.Join(o.root, "work"), "clone-2"); err == nil {
					t.Error("clone of a missing commit isn't an error")
				}
				o.write(main, head)
				o.works("log, again", Log, "work", 10.0)
			})
		}
	}
}

// The objects of alternates are still found, those listed next to a cycle or by
// a repository that is in one included.
func TestAlternatesStillWork(t *testing.T) {
	o := newOutsideTest(t)
	gittest.Run(t, o.root, "init", "--bare", "b.git")
	gittest.Run(t, o.root, "init", "project")
	project := filepath.Join(o.root, "project", ".git")
	head := readTestFile(t, filepath.Join(o.root, "work", ".git", "refs", "heads", "main"))
	o.write(filepath.Join(project, "refs", "heads", "main"), head)

	o.link(filepath.Join(o.root, "b.git"), filepath.Join(project, "b"))
	o.link(project, filepath.Join(o.root, "b.git", "project"))
	o.link(filepath.Join(o.root, "work", ".git"), filepath.Join(o.root, "b.git", "work"))
	o.write(filepath.Join(project, alternatesFile), "/objects\n/b/objects\n")
	o.write(filepath.Join(o.root, "b.git", alternatesFile), "/project/objects\n/work/objects\n")

	if commits := o.works("log", Log, "project", 10.0); !strings.Contains(fmt.Sprint(commits), "OWN") {
		t.Errorf("log: %v", commits)
	}
}
