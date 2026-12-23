package teamsbot

import (
	"encoding/json"
	"strings"

	"golang.org/x/net/html"
)

// fileDownloadInfo is the content type of a file sent with the paperclip.
const fileDownloadInfo = "application/vnd.microsoft.teams.file.download.info"

// Attachment is one entry of an activity's attachments, as Teams sent it. Files,
// Images and HTMLLinks read the kinds a bot usually needs.
type Attachment struct {
	ContentType string `json:"contentType"`
	Name        string `json:"name"`
	// Content depends on ContentType, and is not always an object: Teams adds a
	// text/html copy to most messages, whose content is a JSON string.
	Content    json.RawMessage `json:"content"`
	ContentURL string          `json:"contentUrl"`
}

// File is a file a person sent with the paperclip in a personal chat. Teams
// sends one only to an app whose manifest sets supportsFiles. Download it with
// [FileFetcher].
type File struct {
	Name string
	// DownloadURL carries a short-lived permission to read the file in its query
	// string. Do not log it, and do not store it.
	DownloadURL string
	UniqueID    string
	FileType    string // the extension Teams reports, such as "pdf"
}

// Image is an image a person pasted into the message. Download it with
// [ImageFetcher].
type Image struct {
	Name string
	// ContentType is what Teams declares, often "image/*". Check the bytes with
	// http.DetectContentType before you rely on it.
	ContentType string
	ContentURL  string
}

// Files returns the files the activity carries, in order. An entry that has no
// download address cannot be fetched and is left out.
func (a *Activity) Files() []File {
	var out []File
	for _, att := range a.Attachments {
		if !strings.EqualFold(att.ContentType, fileDownloadInfo) {
			continue
		}
		var info struct {
			DownloadURL string `json:"downloadUrl"`
			UniqueID    string `json:"uniqueId"`
			FileType    string `json:"fileType"`
		}
		if err := json.Unmarshal(att.Content, &info); err != nil || info.DownloadURL == "" {
			continue
		}
		out = append(out, File{Name: att.Name, DownloadURL: info.DownloadURL, UniqueID: info.UniqueID, FileType: info.FileType})
	}
	return out
}

// Images returns the images pasted into the message, in order. An image sent
// with the paperclip is a file: see Files.
func (a *Activity) Images() []Image {
	var out []Image
	for _, att := range a.Attachments {
		if att.ContentURL == "" || !strings.HasPrefix(strings.ToLower(att.ContentType), "image/") {
			continue
		}
		out = append(out, Image{Name: att.Name, ContentType: att.ContentType, ContentURL: att.ContentURL})
	}
	return out
}

// HTMLLinks returns the address of every link in the message's HTML copy, in
// order.
//
// Text has the markup removed, so a link that shows words keeps only the words:
// an address pasted from a browser often arrives as the page's title, and the
// address itself is only in the HTML copy.
func (a *Activity) HTMLLinks() []string {
	var out []string
	for _, att := range a.Attachments {
		if !strings.EqualFold(att.ContentType, "text/html") {
			continue
		}
		var markup string
		if err := json.Unmarshal(att.Content, &markup); err != nil {
			continue // not the documented string, so there is no copy to read
		}
		out = append(out, anchorHrefs(markup)...)
	}
	return out
}

// anchorHrefs is the href of every <a> in markup that has one, in order.
func anchorHrefs(markup string) []string {
	var out []string
	z := html.NewTokenizer(strings.NewReader(markup))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out // the end, or markup the tokenizer cannot go on with
		case html.StartTagToken, html.SelfClosingTagToken:
			name, more := z.TagName()
			if string(name) != "a" {
				continue
			}
			for more {
				var key, val []byte
				key, val, more = z.TagAttr()
				if string(key) == "href" && len(val) > 0 {
					out = append(out, string(val))
				}
			}
		}
	}
}
