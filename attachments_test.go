package teamsbot_test

import (
	"slices"
	"testing"
)

// The ordinary shapes are pinned by the golden file. These are the ones that
// must not be mistaken for a file, an image or a link.

func TestActivity_FilesLeavesOutWhatCannotBeFetched(t *testing.T) {
	act := decode(t, []byte(`{"attachments":[
		{"contentType":"application/vnd.microsoft.teams.file.download.info","name":"no-address.pdf","content":{"uniqueId":"X","fileType":"pdf"}},
		{"contentType":"application/vnd.microsoft.teams.file.download.info","name":"not-an-object.pdf","content":"text"},
		{"contentType":"application/vnd.microsoft.teams.card.file.info","name":"a-card.pdf","content":{"downloadUrl":"https://contoso.sharepoint.com/a"}},
		{"contentType":"application/vnd.microsoft.teams.file.download.info","name":"real.pdf","content":{"downloadUrl":"https://contoso.sharepoint.com/b","fileType":"pdf"}}
	]}`))
	files := act.Files()
	if len(files) != 1 || files[0].Name != "real.pdf" {
		t.Errorf("Files() = %+v, want only real.pdf", files)
	}
}

func TestActivity_ImagesLeavesOutWhatIsNotAPastedImage(t *testing.T) {
	act := decode(t, []byte(`{"attachments":[
		{"contentType":"image/png"},
		{"contentType":"text/html","contentUrl":"https://smba.trafficmanager.net/amer/v3/attachments/1/views/original"},
		{"contentType":"IMAGE/PNG","contentUrl":"https://smba.trafficmanager.net/amer/v3/attachments/2/views/original"}
	]}`))
	images := act.Images()
	if len(images) != 1 || images[0].ContentType != "IMAGE/PNG" {
		t.Errorf("Images() = %+v, want only the last one", images)
	}
}

func TestActivity_HTMLLinksReadsOnlyTheAnchorsOfTheHTMLCopy(t *testing.T) {
	act := decode(t, []byte(`{"attachments":[
		{"contentType":"application/vnd.microsoft.card.adaptive","content":{"body":"<a href=\"https://card.example/\">x</a>"}},
		{"contentType":"text/html","content":{"not":"a string"}},
		{"contentType":"TEXT/HTML","content":"<div><a>bare</a><a name=\"top\">top</a><a href=\"\">empty</a><a title='t' href='https://forms.example/1'>Form</a> https://plain.example/</div>"}
	]}`))
	if got, want := act.HTMLLinks(), []string{"https://forms.example/1"}; !slices.Equal(got, want) {
		t.Errorf("HTMLLinks() = %q, want %q", got, want)
	}
}
