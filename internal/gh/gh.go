package gh

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
)

type PR struct {
	Repo                                 string
	Number                               int
	URL, Title, Author, HeadSHA, BaseSHA string
}

var remoteURL = regexp.MustCompile(`github\.com[:/]([^/]+/[^/]+?)(\.git)?$`)

// RepoOfDir names the GitHub repository checked out in dir, from its origin remote.
func RepoOfDir(dir string) (string, error) {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", fmt.Errorf("%s is not a git checkout with an origin remote", dir)
	}
	m := remoteURL.FindStringSubmatch(strings.TrimSpace(string(out)))
	if m == nil {
		return "", fmt.Errorf("the origin remote of %s is not a GitHub repository", dir)
	}
	return m[1], nil
}

var prURL = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/(\d+)`)

type State struct {
	HeadSHA string
	Closed  bool // merged or closed
	// Reviewed: the signed-in user has submitted a review on HeadSHA.
	Reviewed bool
}

var viewer = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("gh", "api", "user", "--jq", ".login").Output()
	return strings.TrimSpace(string(out)), err
})

func FetchState(url string) (State, error) {
	me, err := viewer()
	if err != nil {
		return State{}, errors.New("cannot read the signed-in GitHub user")
	}
	out, err := exec.Command("gh", "pr", "view", url, "--json", "headRefOid,state,reviews").Output()
	if err != nil {
		return State{}, fmt.Errorf("cannot read %s from GitHub", url)
	}
	var v struct {
		HeadRefOid, State string
		Reviews           []struct {
			Author struct{ Login string }
			State  string
			Commit struct{ Oid string }
		}
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return State{}, fmt.Errorf("cannot read %s from GitHub: unexpected response", url)
	}
	s := State{HeadSHA: v.HeadRefOid, Closed: v.State != "OPEN"}
	for _, r := range v.Reviews {
		if r.Author.Login == me && r.State != "PENDING" && r.Commit.Oid == v.HeadRefOid {
			s.Reviewed = true
		}
	}
	return s, nil
}

func Fetch(url string) (PR, error) {
	m := prURL.FindStringSubmatch(url)
	if m == nil {
		return PR{}, fmt.Errorf("%q is not a GitHub pull request URL", url)
	}
	out, err := exec.Command("gh", "pr", "view", url, "--json", "number,title,url,author,headRefOid,baseRefOid").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			return PR{}, fmt.Errorf("cannot read %s from GitHub: %s", url, line)
		}
		return PR{}, fmt.Errorf("cannot read %s from GitHub: %w", url, err)
	}
	var v struct {
		Number     int
		Title, URL string
		Author     struct{ Login string }
		HeadRefOid string
		BaseRefOid string
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return PR{}, fmt.Errorf("cannot read %s from GitHub: unexpected response", url)
	}
	return PR{Repo: m[1], Number: v.Number, URL: v.URL, Title: v.Title, Author: v.Author.Login,
		HeadSHA: v.HeadRefOid, BaseSHA: v.BaseRefOid}, nil
}
