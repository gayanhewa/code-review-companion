package gh

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

type PR struct {
	Repo                                 string
	Number                               int
	URL, Title, Author, HeadSHA, BaseSHA string
}

var prURL = regexp.MustCompile(`^https://github\.com/([^/]+/[^/]+)/pull/(\d+)`)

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
