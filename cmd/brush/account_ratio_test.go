package brush

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/sagan/ptool/client"
	"github.com/sagan/ptool/config"
	"github.com/sagan/ptool/site"
)

type ratioSite struct {
	site.Site
	cfg    config.SiteConfigStruct
	status site.Status
	err    error
	calls  int
}

func (s *ratioSite) GetName() string                         { return "mteam" }
func (s *ratioSite) GetSiteConfig() *config.SiteConfigStruct { return &s.cfg }
func (s *ratioSite) GetStatus() (*site.Status, error)        { s.calls++; return &s.status, s.err }

type ratioClient struct {
	client.Client
	ts              []*client.Torrent
	paused, resumed []string
	failure         error
}

func (c *ratioClient) GetName() string { return "qb" }
func (c *ratioClient) GetTorrents(_ string, category string, all bool) ([]*client.Torrent, error) {
	if category != "_brush" || !all {
		panic("unexpected scope")
	}
	return c.ts, nil
}
func (c *ratioClient) PauseTorrents(h []string) error {
	c.paused = append(c.paused, h...)
	return c.failure
}
func (c *ratioClient) ResumeTorrents(h []string) error {
	c.resumed = append(c.resumed, h...)
	return c.failure
}
func (c *ratioClient) PurgeCache() {}

func TestRatioTransitions(t *testing.T) {
	dir := t.TempDir()
	s := &ratioSite{cfg: config.SiteConfigStruct{BrushStopRatio: 2, BrushResumeRatio: 1.5, BrushPauseOnStop: true}, status: site.Status{UserName: "tester", UserDownloaded: 1000}}
	torrent := func(hash, state string) *client.Torrent {
		return &client.Torrent{InfoHash: hash, State: state, Category: "_brush", Tags: []string{"site:mteam"}, Atime: 123}
	}
	c := &ratioClient{ts: []*client.Torrent{torrent("a", "seeding"), torrent("b", "downloading"), torrent("manual", "completed"), torrent("other", "seeding"), torrent("outside", "seeding")}}
	c.ts[3].Tags = []string{"site:other"}
	c.ts[4].Category = "movies"
	check := func(up int64, sim, want bool) {
		t.Helper()
		s.status.UserUploaded = up
		hold, err := checkAccountRatio(c, s, dir, sim)
		if err != nil || hold != want {
			t.Fatalf("up=%d hold=%v err=%v", up, hold, err)
		}
	}
	check(1999, false, false)
	check(2000, true, true)
	files, _ := os.ReadDir(dir)
	if len(c.paused) != 0 || len(files) != 0 {
		t.Fatal("dry run changed state")
	}
	check(2000, false, true)
	if !slices.Equal(c.paused, []string{"a", "b"}) {
		t.Fatal(c.paused)
	}
	c.ts[0].State = "completed"
	c.ts[1].State = "paused"
	c.ts[1].Atime++
	check(1500, false, true)
	check(1499, true, true)
	if len(c.resumed) != 0 || len(c.paused) != 2 {
		t.Fatal("unexpected mutation")
	}
	c.failure = errors.New("offline")
	if _, err := checkAccountRatio(c, s, dir, false); err == nil {
		t.Fatal("lost resume error")
	}
	c.failure = nil
	c.resumed = nil
	check(1499, false, true)
	check(1750, false, false)
	if !slices.Equal(c.resumed, []string{"a"}) {
		t.Fatal(c.resumed)
	}
}

func TestRatioPolicy(t *testing.T) {
	dir := t.TempDir()
	s := &ratioSite{}
	c := &ratioClient{}
	if h, e := checkAccountRatio(c, s, dir, false); h || e != nil || s.calls != 0 {
		t.Fatal("disabled")
	}
	s.cfg.BrushStopRatio = 2
	for _, scenario := range []string{"zero", "negative", "offline", "bad threshold"} {
		s.status = site.Status{UserDownloaded: 1, UserUploaded: 3}
		s.err = nil
		switch scenario {
		case "zero":
			s.status.UserDownloaded = 0
		case "negative":
			s.status.UserUploaded = -1
		case "offline":
			s.err = errors.New("offline")
		case "bad threshold":
			s.cfg.BrushResumeRatio = 3
		}
		if h, e := checkAccountRatio(c, s, dir, false); !h || e == nil {
			t.Fatal(scenario)
		}
	}
	s.cfg.BrushResumeRatio = 0
	if h, e := checkAccountRatio(c, s, dir, false); !h || e != nil {
		t.Fatal(h, e)
	}
	s.status.UserUploaded = 1
	if h, e := checkAccountRatio(c, s, dir, false); h || e != nil {
		t.Fatal(h, e)
	}
}

func TestFailedPauseDoesNotClaimManualStop(t *testing.T) {
	dir := t.TempDir()
	s := &ratioSite{cfg: config.SiteConfigStruct{BrushStopRatio: 2, BrushPauseOnStop: true}, status: site.Status{UserUploaded: 2, UserDownloaded: 1}}
	task := &client.Torrent{InfoHash: "a", Category: "_brush", Tags: []string{"site:mteam"}, State: "seeding", Atime: 123}
	c := &ratioClient{ts: []*client.Torrent{task}, failure: errors.New("pause failed")}
	if _, err := checkAccountRatio(c, s, dir, false); err == nil {
		t.Fatal("expected pause error")
	}
	task.State = "completed"
	c.failure = nil
	s.status.UserUploaded = 1
	if _, err := checkAccountRatio(c, s, dir, false); err != nil {
		t.Fatal(err)
	}
	if len(c.resumed) > 0 {
		t.Fatal("resumed a manually stopped torrent")
	}
}
