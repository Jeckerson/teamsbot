package teamsbot_test

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Jeckerson/teamsbot"
)

const (
	fileURL  = "https://contoso-my.sharepoint.com/personal/ada_contoso_com/_layouts/15/download.aspx?UniqueId=1&tempauth=SECRET-GRANT"
	imageURL = "https://smba.trafficmanager.net/emea/v3/attachments/0-SECRET-IMAGE/views/original"
)

func fetchFile(n *network, address string, maxBytes int64) ([]byte, error) {
	return teamsbot.FileFetcher{Client: n.client(), MaxBytes: maxBytes}.Fetch(ctx, teamsbot.File{DownloadURL: address, FileType: "pdf"})
}

func fetchImage(n *network, tokens teamsbot.TokenProvider, serviceURL, address string, maxBytes int64) ([]byte, error) {
	return teamsbot.ImageFetcher{Client: n.client(), Tokens: tokens, MaxBytes: maxBytes}.
		Fetch(ctx, teamsbot.ConversationRef{ServiceURL: serviceURL}, teamsbot.Image{ContentURL: address})
}

func TestFileFetcher_FetchesFromSharePointWithoutACredential(t *testing.T) {
	n := answering(http.StatusOK, "%PDF-1.7")
	for _, file := range decode(t, fixture(t, "file-personal")).Files() {
		got, err := teamsbot.FileFetcher{Client: n.client(), MaxBytes: 1 << 20}.Fetch(ctx, file)
		if err != nil || string(got) != "%PDF-1.7" {
			t.Errorf("%s: %q, %v", file.Name, got, err)
		}
	}
	if len(n.seen()) != 2 {
		t.Fatalf("%d requests, want one for each file", len(n.seen()))
	}
	for _, r := range n.seen() {
		if r.URL.Host != "contoso-my.sharepoint.com" || r.Header.Get("Authorization") != "" {
			t.Errorf("asked %s with Authorization %q", r.URL.Host, r.Header.Get("Authorization"))
		}
	}
}

func TestFileFetcher_RefusesEveryOtherAddress(t *testing.T) {
	for name, address := range map[string]string{
		"another host":         "https://evil.example/download.aspx",
		"http":                 "http://contoso.sharepoint.com/download.aspx",
		"a lookalike host":     "https://contoso.sharepoint.com.evil.example/download.aspx",
		"the name in the path": "https://evil.example/contoso.sharepoint.com/download.aspx",
		"the name as userinfo": "https://contoso.sharepoint.com@evil.example/download.aspx",
		"userinfo":             "https://user@contoso.sharepoint.com/download.aspx",
		"the bare domain":      "https://sharepoint.com/download.aspx",
		"two labels":           "https://a.contoso.sharepoint.com/download.aspx",
		"an empty label":       "https://.sharepoint.com/download.aspx",
		"another port":         "https://contoso.sharepoint.com:8443/download.aspx",
		"not a URL":            "://",
		"nothing":              "",
	} {
		n := answering(http.StatusOK, "x")
		if _, err := fetchFile(n, address, 1<<20); !errors.Is(err, teamsbot.ErrFileURLRefused) {
			t.Errorf("%s: err = %v, want ErrFileURLRefused", name, err)
		}
		if len(n.seen()) != 0 {
			t.Errorf("%s: a request was sent", name)
		}
	}
}

func TestFileFetcher_ChecksEveryRedirect(t *testing.T) {
	follow := func(hops ...string) (*network, []byte, error) {
		n := &network{}
		n.respond = func(r *http.Request) (*http.Response, error) {
			if done := len(n.seen()); done <= len(hops) {
				return redirect(r, hops[done-1]), nil
			}
			return response(r, http.StatusOK, "the file"), nil
		}
		body, err := fetchFile(n, fileURL, 1<<20)
		return n, body, err
	}
	const next = "https://contoso.sharepoint.com/moved"

	if _, body, err := follow(next, next, next); err != nil || string(body) != "the file" {
		t.Errorf("three redirects inside SharePoint: %q, %v; want the file", body, err)
	}
	if _, _, err := follow(next, next, next, next); err == nil {
		t.Error("four redirects were followed")
	}
	n, _, err := follow(next, "https://evil.example/x")
	if !errors.Is(err, teamsbot.ErrFileURLRefused) {
		t.Errorf("a redirect away: err = %v, want ErrFileURLRefused", err)
	}
	for _, r := range n.seen() {
		if r.URL.Host == "evil.example" {
			t.Error("the redirect away was followed")
		}
	}
}

func TestImageFetcher_SendsTheTokenToTheActivitysOwnAttachments(t *testing.T) {
	act := decode(t, fixture(t, "image-pasted"))
	n := answering(http.StatusOK, "an image")
	got, err := teamsbot.ImageFetcher{Client: n.client(), Tokens: &tokenCounter{}, MaxBytes: 1 << 20}.Fetch(ctx, act.Ref(), act.Images()[0])
	if err != nil || string(got) != "an image" {
		t.Fatalf("Fetch() = %q, %v", got, err)
	}
	r := n.seen()[0]
	if r.Method != http.MethodGet || r.URL.String() != act.Images()[0].ContentURL || r.Header.Get("Authorization") != "Bearer SECRET-BOT-TOKEN" {
		t.Errorf("%s %s with Authorization %q", r.Method, r.URL, r.Header.Get("Authorization"))
	}
}

// Refused before a token is even asked for.
func TestImageFetcher_RefusesEveryOtherAddress(t *testing.T) {
	const host = "https://smba.trafficmanager.net"
	for name, tc := range map[string]struct{ service, address string }{
		"another Microsoft host":      {emea, "https://smba.infra.gcc.teams.microsoft.com/emea/v3/attachments/1/views/original"},
		"a host both agree on":        {"https://evil.example/emea/", "https://evil.example/emea/v3/attachments/1/views/original"},
		"a lookalike host":            {emea, "https://smba.trafficmanager.net.evil.example/emea/v3/attachments/1/views/original"},
		"http":                        {emea, "http://smba.trafficmanager.net/emea/v3/attachments/1/views/original"},
		"a port":                      {emea, host + ":8443/emea/v3/attachments/1/views/original"},
		"userinfo":                    {emea, "https://user@smba.trafficmanager.net/emea/v3/attachments/1/views/original"},
		"another API":                 {emea, host + "/emea/v3/conversations/a:1/activities"},
		"another region":              {emea, host + "/amer/v3/attachments/1/views/original"},
		"no region":                   {emea, host + "/v3/attachments/1/views/original"},
		"a dot segment":               {emea, host + "/emea/v3/attachments/../conversations/a:1/activities"},
		"an escaped dot segment":      {emea, host + "/emea/v3/attachments/%2e%2e/conversations"},
		"an escaped slash":            {emea, host + "/emea/v3/attachments/x%2F..%2F..%2Fconversations"},
		"the attachments, without id": {emea, host + "/emea/v3/attachments/"},
		"a relative address":          {emea, "/emea/v3/attachments/1/views/original"},
		"not a URL":                   {emea, "://"},
		"nothing":                     {emea, ""},
		"no serviceUrl":               {"", imageURL},
	} {
		n, tokens := answering(http.StatusOK, "x"), &tokenCounter{}
		if _, err := fetchImage(n, tokens, tc.service, tc.address, 1<<20); !errors.Is(err, teamsbot.ErrFileURLRefused) {
			t.Errorf("%s: err = %v, want ErrFileURLRefused", name, err)
		}
		if len(n.seen()) != 0 || tokens.asked.Load() != 0 {
			t.Errorf("%s: %d requests and %d tokens, want none", name, len(n.seen()), tokens.asked.Load())
		}
	}
}

func TestImageFetcher_DoesNotFollowARedirect(t *testing.T) {
	n := &network{respond: func(r *http.Request) (*http.Response, error) {
		return redirect(r, "https://smba.trafficmanager.net/emea/v3/attachments/2/views/original"), nil
	}}
	if _, err := fetchImage(n, &tokenCounter{}, emea, imageURL, 1<<20); err == nil {
		t.Error("no error for a redirect")
	}
	if len(n.seen()) != 1 {
		t.Errorf("%d requests, want 1", len(n.seen()))
	}
}

// meter is a body that records how far it was read.
type meter struct{ size, read int }

func (m *meter) Read(p []byte) (int, error) {
	if m.read >= m.size {
		return 0, io.EOF
	}
	n := min(len(p), m.size-m.read)
	copy(p, bytes.Repeat([]byte("a"), n))
	m.read += n
	return n, nil
}

func (m *meter) Close() error { return nil }

// The limit holds whether or not the server says how long the body is, and holds
// while the body is read, so nobody can fill the memory with one file.
func TestFetchers_HoldTheLimit(t *testing.T) {
	const limit = 100
	fetchers := map[string]struct {
		fetch func(n *network) ([]byte, error)
	}{
		"file":  {func(n *network) ([]byte, error) { return fetchFile(n, fileURL, limit) }},
		"image": {func(n *network) ([]byte, error) { return fetchImage(n, &tokenCounter{}, emea, imageURL, limit) }},
	}
	for name, f := range fetchers {
		for _, tc := range []struct {
			name     string
			size     int
			declared int64
			ok       bool
			maxRead  int
		}{
			{"at the limit", limit, limit, true, limit},
			{"at the limit, length not declared", limit, -1, true, limit},
			{"over the limit", limit + 1, limit + 1, false, 0},
			{"far over the limit, length not declared", limit * 100, -1, false, limit + 1},
			{"far over the limit, length declared wrong", limit * 100, 5, false, limit + 1},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				body := &meter{size: tc.size}
				n := &network{respond: func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusOK, Body: body, ContentLength: tc.declared, Header: http.Header{}, Request: r}, nil
				}}
				got, err := f.fetch(n)
				if tc.ok && (err != nil || len(got) != tc.size) {
					t.Errorf("%d bytes, %v; want all %d", len(got), err, tc.size)
				}
				if !tc.ok && (!errors.Is(err, teamsbot.ErrFileTooLarge) || got != nil) {
					t.Errorf("%d bytes, %v; want none and ErrFileTooLarge", len(got), err)
				}
				if body.read > tc.maxRead {
					t.Errorf("read %d bytes, want at most %d", body.read, tc.maxRead)
				}
			})
		}
	}
}

func TestFetchers_RefuseToRunWithoutALimitOrAToken(t *testing.T) {
	n := answering(http.StatusOK, "x")
	if _, err := fetchFile(n, fileURL, 0); err == nil {
		t.Error("a file was fetched without a limit")
	}
	if _, err := fetchImage(n, &tokenCounter{}, emea, imageURL, 0); err == nil {
		t.Error("an image was fetched without a limit")
	}
	if _, err := fetchImage(n, nil, emea, imageURL, 1); err == nil {
		t.Error("an image was fetched without a token")
	}
	if len(n.seen()) != 0 {
		t.Errorf("%d requests were sent", len(n.seen()))
	}
}

// A file's address is a permission to read it, and an error ends up in a log.
func TestFetchers_NoErrorCarriesTheAddressOrTheToken(t *testing.T) {
	networks := map[string]*network{
		"a refusal":     answering(http.StatusForbidden, "SECRET-ANSWER"),
		"no connection": {respond: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset by peer") }},
		"a redirect away": {respond: func(r *http.Request) (*http.Response, error) {
			return redirect(r, "https://evil.example/?SECRET-NEXT"), nil
		}},
	}
	for name, n := range networks {
		_, fileErr := fetchFile(n, fileURL, 1<<20)
		_, imageErr := fetchImage(n, &tokenCounter{}, emea, imageURL, 1<<20)
		for _, err := range []error{fileErr, imageErr} {
			if err == nil {
				t.Errorf("%s: no error", name)
			} else if strings.Contains(err.Error(), "SECRET") {
				t.Errorf("%s: err = %v", name, err)
			}
		}
	}
	_, fileErr := fetchFile(networks["a refusal"], strings.Replace(fileURL, "sharepoint.com", "evil.example", 1), 1<<20)
	_, imageErr := fetchImage(networks["a refusal"], &tokenCounter{}, emea, strings.Replace(imageURL, "/emea/", "/amer/", 1), 1<<20)
	for _, err := range []error{fileErr, imageErr} {
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("a refused address: err = %v", err)
		}
	}
}
