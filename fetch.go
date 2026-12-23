package teamsbot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

var (
	// ErrFileURLRefused means the address of a file or an image, or a redirect
	// from it, is not where Teams keeps them. Nothing was fetched from there and
	// no token was sent.
	ErrFileURLRefused = errors.New("teamsbot: refused to fetch from this address")
	// ErrFileTooLarge means the file or image is over the fetcher's MaxBytes.
	// Nothing of it is returned.
	ErrFileTooLarge = errors.New("teamsbot: the file is over the size limit")
)

const (
	// fetchTimeout bounds one download, redirects and body included.
	fetchTimeout = 30 * time.Second
	// maxFileRedirects is how many redirects a file download follows. Each one is
	// checked like the first address.
	maxFileRedirects = 3
	// sharePointDomain is where Teams keeps a file a person sends. OneDrive is
	// <name>-my.sharepoint.com and a team's files are <name>.sharepoint.com.
	sharePointDomain = ".sharepoint.com"
	// attachmentsAPI is where the Bot Connector keeps a pasted image, relative to
	// the activity's serviceUrl.
	attachmentsAPI = "/v3/attachments/"
)

// FileFetcher downloads a file a person sent with the paperclip.
//
// The address comes from a message, so it is checked before anything connects to
// it: https, on the default port, on a host directly under sharepoint.com. No
// token is sent, because the address carries its own permission. Any
// organisation's SharePoint is accepted, so keep HandlerConfig.Tenants narrow.
type FileFetcher struct {
	// Client makes the request. nil means a plain http.Client. Its redirect
	// policy is not used.
	Client *http.Client
	// MaxBytes is the largest file to return. Required.
	MaxBytes int64
}

// Fetch returns the bytes of file.
func (f FileFetcher) Fetch(ctx context.Context, file File) ([]byte, error) {
	if err := checkFileURL(file.DownloadURL); err != nil {
		return nil, err
	}
	client := http.Client{}
	if f.Client != nil {
		client = *f.Client
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxFileRedirects {
			return fmt.Errorf("more than %d redirects", maxFileRedirects)
		}
		return checkFileURL(req.URL.String())
	}
	return download(ctx, &client, file.DownloadURL, "", f.MaxBytes)
}

// ImageFetcher downloads an image a person pasted into a message.
//
// A pasted image is kept by the Bot Connector, which gives it only to the bot's
// own token. That token is the bot's whole identity to Teams, so it is sent only
// when the address is the attachments API at exactly the activity's own
// serviceUrl, and no redirect is followed.
type ImageFetcher struct {
	// Tokens gives the bot's token. Required.
	Tokens TokenProvider
	// Client makes the request. nil means a plain http.Client. Its redirect
	// policy is not used.
	Client *http.Client
	// MaxBytes is the largest image to return. Required.
	MaxBytes int64
}

// Fetch returns the bytes of image, which was pasted into the activity ref was
// taken from.
func (f ImageFetcher) Fetch(ctx context.Context, ref ConversationRef, image Image) ([]byte, error) {
	if f.Tokens == nil {
		return nil, errors.New("teamsbot: ImageFetcher needs Tokens")
	}
	if f.MaxBytes <= 0 {
		return nil, errNoSizeLimit
	}
	if err := checkImageURL(ref.ServiceURL, image.ContentURL); err != nil {
		return nil, err
	}
	token, err := f.Tokens.Token(ctx)
	if err != nil {
		return nil, err
	}
	client := f.Client
	if client == nil {
		client = &http.Client{}
	}
	return download(ctx, withoutRedirects(client), image.ContentURL, token, f.MaxBytes)
}

var errNoSizeLimit = errors.New("teamsbot: a fetch needs MaxBytes above zero")

// download gets address, which the caller has checked, and returns its body when
// that is no longer than maxBytes. token may be empty. Errors name the host and
// never the address.
func download(ctx context.Context, client *http.Client, address, token string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		return nil, errNoSizeLimit
	}
	host := hostOf(address)
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fmt.Errorf("teamsbot: fetch from %s: the request could not be built", host)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("teamsbot: fetch from %s: %w", host, withoutURL(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("teamsbot: fetch from %s: %w", host, &StatusError{StatusCode: resp.StatusCode})
	}
	if resp.ContentLength > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes, over %d", ErrFileTooLarge, resp.ContentLength, maxBytes)
	}
	// One byte over the limit is enough to know, whatever length was declared.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("teamsbot: read from %s: %w", host, err)
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("%w: over %d bytes", ErrFileTooLarge, maxBytes)
	}
	return body, nil
}

// checkFileURL returns an error wrapping ErrFileURLRefused unless raw is https,
// on the default port, without userinfo, on a host exactly one label under
// sharePointDomain.
func checkFileURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: the URL does not parse", ErrFileURLRefused)
	}
	host := strings.ToLower(u.Hostname())
	label, onDomain := strings.CutSuffix(host, sharePointDomain)
	switch {
	case u.Scheme != "https":
		return fmt.Errorf("%w: scheme %q on host %q, want https", ErrFileURLRefused, u.Scheme, host)
	case !onDomain || label == "" || strings.Contains(label, "."):
		return fmt.Errorf("%w: host %q is not SharePoint or OneDrive", ErrFileURLRefused, host)
	case u.User != nil || u.Port() != "":
		return fmt.Errorf("%w: host %q with userinfo or a port", ErrFileURLRefused, host)
	}
	return nil
}

// checkImageURL returns an error wrapping ErrFileURLRefused unless contentURL is
// the attachments API at the address serviceURL names.
//
// The path has to be spelled plainly, with no dot segment and no escaped
// character, because either could make it mean something else to the server than
// it does here.
func checkImageURL(serviceURL, contentURL string) error {
	service, errS := url.Parse(serviceURL)
	content, errC := url.Parse(contentURL)
	if errS != nil || errC != nil {
		return fmt.Errorf("%w: the URL does not parse", ErrFileURLRefused)
	}
	host := strings.ToLower(content.Hostname())
	api := strings.TrimRight(service.Path, "/") + attachmentsAPI
	switch {
	case checkConnectorURL(contentURL) != nil:
		return fmt.Errorf("%w: host %q is not a plain https Bot Connector address", ErrFileURLRefused, host)
	case host != strings.ToLower(service.Hostname()):
		return fmt.Errorf("%w: host %q is not the serviceUrl's host %q", ErrFileURLRefused, host, hostOf(serviceURL))
	case content.RawPath != "" || path.Clean(content.Path) != content.Path:
		return fmt.Errorf("%w: a path on host %q that is not spelled plainly", ErrFileURLRefused, host)
	case !strings.HasPrefix(content.Path, api) || len(content.Path) == len(api):
		return fmt.Errorf("%w: a path on host %q outside the serviceUrl's attachments", ErrFileURLRefused, host)
	}
	return nil
}
