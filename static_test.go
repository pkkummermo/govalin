package govalin_test

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pkkummermo/govalin"
	"github.com/pkkummermo/govalin/govalintest"
	"github.com/stretchr/testify/assert"
)

//go:embed internal/testdata/static
var staticTestFiles embed.FS

func TestStaticFS(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Contains(
			t,
			client.Get("/fs/index.html"),
			"Hello world",
			"Should serve index.html from embedded files",
		)
		assert.Contains(
			t,
			client.Get("/fs/"),
			"Hello world",
			"Should serve index.html from embedded files on /",
		)
		assert.Contains(
			t,
			client.Get("/fs/sub/test.html"),
			"Sub hello world",
			"Should serve subfolder html files from embedded files",
		)
		notFoundResponse := client.GetResponse("/fs/non-existing-path")
		notFoundBody := readBody(t, notFoundResponse)
		assert.Contains(
			t,
			notFoundBody,
			"page not found",
			"Should contain not found",
		)
		assert.Equal(
			t,
			404,
			notFoundResponse.StatusCode,
			"Should return 404",
		)
	})
}

func TestStaticFSSPAMode(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fsspa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.
			WithFS(staticRoot).
			EnableSPAMode(true)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Contains(
			t,
			client.Get("/fsspa/index.html"),
			"Hello world",
			"Should serve index.html from embedded files",
		)
		assert.Contains(
			t,
			client.Get("/fsspa/non/existing/path"),
			"Hello world",
			"Should serve index.html with SPA mode",
		)
		assert.Contains(
			t,
			client.Get("/fsspa/sub/test.html"),
			"Sub hello world",
			"Should serve files if they exist ahead of SPA index.html",
		)
	})
}

func TestStaticFolder(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Contains(
			t,
			client.Get("/static/index.html"),
			"Hello world",
			"Should serve index.html from embedded files",
		)
		assert.Contains(
			t,
			client.Get("/static/"),
			"Hello world",
			"Should serve index.html from embedded files on /",
		)
		assert.Contains(
			t,
			client.Get("/static/sub/test.html"),
			"Sub hello world",
			"Should serve subfolder html files from embedded files",
		)
		notFoundResponse := client.GetResponse("/static/non-existing-path")
		notFoundBody := readBody(t, notFoundResponse)
		assert.Contains(
			t,
			notFoundBody,
			"page not found",
			"Should contain not found",
		)
		assert.Equal(
			t,
			404,
			notFoundResponse.StatusCode,
			"Should return 404",
		)
	})
}

// TestStaticServesRanges covers static files going through Call rather than
// past it: a large file can be resumed and seeked into, on both mount kinds.
func TestStaticServesRanges(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/fs", "/static"} {
			full := readBody(t, client.GetResponse(mount+"/index.html"))

			partial := client.GetRange(mount+"/index.html", 0, 4)
			assert.Equal(
				t,
				206,
				partial.StatusCode,
				"A ranged request for a file on %s should be answered with a 206",
				mount,
			)
			assert.Equal(
				t,
				full[:5],
				readBody(t, partial),
				"A 206 from %s should carry exactly the requested bytes",
				mount,
			)
		}
	})
}

// TestStaticServesHead covers what a static mount answers a cache probe: the
// file server underneath already suppresses the body and sends the headers that
// describe the file, so only the route lookup stood between a HEAD and them.
func TestStaticServesHead(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/fs", "/static"} {
			served := client.GetResponse(mount + "/index.html")
			body := readBody(t, served)

			headed := client.HeadResponse(mount + "/index.html")

			assert.Equal(t, http.StatusOK, headed.StatusCode, "A HEAD on %s should be served", mount)
			assert.Equal(
				t,
				served.Header.Get("ETag"),
				headed.Header.Get("ETag"),
				"A HEAD on %s should carry the same validator as the GET",
				mount,
			)
			assert.Equal(
				t,
				int64(len(body)),
				headed.ContentLength,
				"A HEAD on %s should describe the length of the file",
				mount,
			)
			assert.Empty(t, readBody(t, headed), "A HEAD on %s should carry no body", mount)
		}
	})
}

// TestStaticDerivesValidators covers both mount kinds getting a validator
// without being asked: a disk mount from modification time and size, an
// embedded one — which reports no modification time at all — from its content.
func TestStaticDerivesValidators(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/fs", "/static"} {
			served := client.GetResponse(mount + "/index.html")
			etag := served.Header.Get("ETag")

			assert.NotEmpty(t, etag, "A file served from %s should carry a validator", mount)
			assert.Contains(t, readBody(t, served), "Hello world", "%s should serve the file", mount)

			revalidated := revalidate(t, client, http.MethodGet, mount+"/index.html", etag)
			assert.Equal(
				t,
				http.StatusNotModified,
				revalidated.StatusCode,
				"Revalidating a file on %s should be answered with a 304",
				mount,
			)
			assert.Empty(t, readBody(t, revalidated), "A 304 from %s should carry no body", mount)
		}
	})
}

// TestStaticDerivesValidatorsForDirectoryIndexes covers the URL a static site is
// asked for most: the mount root, and any directory holding an index.html. These
// used to be handed to http.FileServer, which sends no validator, so the SPA
// shell on an embedded mount was the one file that could not be revalidated.
func TestStaticDerivesValidatorsForDirectoryIndexes(t *testing.T) {
	bundle := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("shell")}}

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(bundle)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mountRoot := range []string{"/fs/", "/static/"} {
			served := client.GetResponse(mountRoot)
			etag := served.Header.Get("ETag")

			assert.NotEmpty(t, etag, "%s should carry a validator", mountRoot)

			revalidated := revalidate(t, client, http.MethodGet, mountRoot, etag)
			assert.Equal(
				t,
				http.StatusNotModified,
				revalidated.StatusCode,
				"Revalidating %s should be answered with a 304",
				mountRoot,
			)
		}
	})
}

// TestStaticSendsNoFreshnessByDefault pins the asymmetry between the two halves
// of caching a static mount. A validator is advisory, so it is derived without
// being asked; a lifetime is a promise the client holds the framework to, and
// nothing govalin knows about a directory says how long its files stay current.
func TestStaticSendsNoFreshnessByDefault(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/fs", "/static"} {
			served := client.GetResponse(mount + "/index.html")

			assert.NotEmpty(t, served.Header.Get("ETag"), "A file on %s should still be validated", mount)
			assert.Empty(
				t,
				served.Header.Get("Cache-Control"),
				"A file on %s should promise no lifetime nobody asked for",
				mount,
			)
		}
	})
}

// TestStaticCacheForAppliesToEveryFileTheMountServes covers the one line that
// turns a bundle from one round trip per asset per page load into none: the
// mount's lifetime reaches the files below it, the index a directory serves,
// and the 304 that renews a stored copy.
func TestStaticCacheForAppliesToEveryFileTheMountServes(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot).CacheFor(time.Hour)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static").CacheFor(time.Hour)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/fs", "/static"} {
			for _, path := range []string{"/sub/test.html", "/"} {
				served := client.GetResponse(mount + path)

				assert.Equal(
					t,
					"max-age=3600",
					served.Header.Get("Cache-Control"),
					"%s%s should carry the lifetime its mount declared",
					mount, path,
				)
			}

			etag := client.GetResponse(mount + "/index.html").Header.Get("ETag")
			revalidated := revalidate(t, client, http.MethodGet, mount+"/index.html", etag)

			assert.Equal(
				t,
				http.StatusNotModified,
				revalidated.StatusCode,
				"A client on %s that comes back with the validator should get a 304",
				mount,
			)
			assert.Equal(
				t,
				"max-age=3600",
				revalidated.Header.Get("Cache-Control"),
				"A 304 from %s should renew the lifetime of the stored copy",
				mount,
			)
		}
	})
}

// TestStaticSPAShellIsNeverFresh covers the one file a SPA mount must not
// promise anything about. The shell names the hashed bundles, so a client
// holding an old one asks for assets a deploy has already replaced — and it is
// served at every URL the app routes, so a stale copy is the whole app.
func TestStaticSPAShellIsNeverFresh(t *testing.T) {
	bundle := fstest.MapFS{
		"index.html":      &fstest.MapFile{Data: []byte("shell")},
		"assets/app.js":   &fstest.MapFile{Data: []byte("bundled")},
		"docs/index.html": &fstest.MapFile{Data: []byte("docs shell")},
	}

	app := newTestApp()
	app.Static("/spa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(bundle).EnableSPAMode(true).CacheFor(time.Hour)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		shellURLs := []string{"/spa/index.html", "/spa/", "/spa/some/client/route", "/spa/docs/"}
		for _, shellURL := range shellURLs {
			assert.Equal(
				t,
				"no-cache",
				client.GetResponse(shellURL).Header.Get("Cache-Control"),
				"The shell served at %s should be checked on every use",
				shellURL,
			)
		}

		asset := client.GetResponse("/spa/assets/app.js")
		assert.Equal(
			t,
			"max-age=3600",
			asset.Header.Get("Cache-Control"),
			"What the shell points at is what the mount's lifetime is for",
		)
	})
}

// TestStaticSPAShellRevalidatesCheaply is what makes a shell that is never
// fresh affordable: the client keeps its copy and is told to keep it, so
// checking costs headers rather than the bundle.
func TestStaticSPAShellRevalidatesCheaply(t *testing.T) {
	bundle := fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("shell")}}

	app := newTestApp()
	app.Static("/spa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(bundle).EnableSPAMode(true)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		served := client.GetResponse("/spa/")

		assert.Equal(
			t,
			"no-cache",
			served.Header.Get("Cache-Control"),
			"A SPA mount that declared no lifetime should still keep its shell out of a heuristic",
		)

		revalidated := revalidate(t, client, http.MethodGet, "/spa/", served.Header.Get("ETag"))
		assert.Equal(t, http.StatusNotModified, revalidated.StatusCode, "Checking should be answered with a 304")
		assert.Empty(t, readBody(t, revalidated), "A 304 should carry no shell")
	})
}

// TestStaticIndexKeepsTheMountLifetimeWithoutSPAMode pins the scope of that
// exception. Outside SPA mode a mount has no shell — index.html is a file like
// any other, and a mount that quietly meant "every file except one" would be
// harder to reason about than one that means what it says.
func TestStaticIndexKeepsTheMountLifetimeWithoutSPAMode(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static").CacheFor(time.Hour)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Equal(
			t,
			"max-age=3600",
			client.GetResponse("/static/index.html").Header.Get("Cache-Control"),
			"A plain mount serves index.html under the lifetime it declared",
		)
	})
}

// TestStaticLeavesTheFileServerItsWork pins the other half of that split: a
// directory with no index.html is still the file server's to list, and a
// directory reached without its trailing slash is still its to redirect.
func TestStaticLeavesTheFileServerItsWork(t *testing.T) {
	indexless := fstest.MapFS{"notes/readme.txt": &fstest.MapFile{Data: []byte("notes")}}

	app := newTestApp()
	app.Static("/listing", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(indexless)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		client.HTTP().CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}

		listing := client.GetResponse("/listing/")
		assert.Equal(t, 200, listing.StatusCode, "A mount with no index should still be listed")
		assert.Contains(t, readBody(t, listing), "notes", "The listing should name the directory's entries")
		assert.Empty(t, listing.Header.Get("ETag"), "A generated listing has no validator to derive")

		redirect := client.GetResponse("/static/sub")
		assert.Equal(
			t,
			http.StatusMovedPermanently,
			redirect.StatusCode,
			"A directory without its trailing slash should still redirect",
		)
	})
}

// TestStaticResolvesADirectoryBelowTheMount covers the round trip a directory is
// reached by: the file server redirects '/sub' to '/sub/', and that destination
// has to resolve. The name handed to the file system is derived from the URL,
// and io/fs refuses one with a trailing slash, so the redirect used to point at
// a 404 and every directory below a mount was unreachable.
func TestStaticResolvesADirectoryBelowTheMount(t *testing.T) {
	bundle := fstest.MapFS{
		"sub/index.html":   &fstest.MapFile{Data: []byte("Sub hello world")},
		"notes/readme.txt": &fstest.MapFile{Data: []byte("notes")},
	}

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(bundle)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		indexed := client.GetResponse("/fs/sub/")
		assert.Equal(t, 200, indexed.StatusCode, "A directory holding an index.html should serve it")
		assert.Contains(t, readBody(t, indexed), "Sub hello world", "The directory's own index should be the body")
		assert.NotEmpty(
			t,
			indexed.Header.Get("ETag"),
			"A directory index goes through Call, so it carries a validator like any other file",
		)

		listed := client.GetResponse("/fs/notes/")
		assert.Equal(t, 200, listed.StatusCode, "A directory without an index.html should be listed")
		assert.Contains(t, readBody(t, listed), "readme.txt", "The listing should name the directory's entries")

		// The redirect the file server answers '/sub' with, followed by the client.
		followed := client.GetResponse("/static/sub")
		assert.Equal(
			t,
			200,
			followed.StatusCode,
			"The redirect from a directory reached without its trailing slash has to land somewhere",
		)
		assert.Contains(t, readBody(t, followed), "test.html", "It lands on the listing of the directory it named")
	})
}

// TestStaticRedirectsAFileAskedForAsADirectory pins the other half of what a
// trailing slash means. It names a directory, so a name that turns out to hold a
// file is answered with the redirect to its canonical URL rather than served at
// both spellings.
func TestStaticRedirectsAFileAskedForAsADirectory(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		client.HTTP().CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}

		response := client.GetResponse("/static/sub/test.html/?page=2")
		assert.Equal(
			t,
			http.StatusMovedPermanently,
			response.StatusCode,
			"A file asked for as a directory should be redirected, not served at a second URL",
		)

		location, locationErr := response.Location()
		assert.Nil(t, locationErr, "The redirect should carry a location")
		assert.Equal(t, "/static/sub/test.html", location.Path, "It should point at the file's canonical URL")
		assert.Equal(t, "page=2", location.RawQuery, "A framework redirect keeps the query it was asked with")
	})
}

// TestStaticRedirectsTheMountRootToItsCanonicalURL covers the one URL the file
// server underneath cannot canonicalize: at the mount root the mount path is the
// whole URL, so stripping it leaves an empty path, which net/http rewrites to
// '/' and serves. Only the router still knows the mount path was a prefix, so
// the redirect that keeps the slashless spelling from being a second URL for the
// mount root is govalin's to answer.
func TestStaticRedirectsTheMountRootToItsCanonicalURL(t *testing.T) {
	staticRoot, _ := fs.Sub(staticTestFiles, "internal/testdata/static")

	app := newTestApp()
	app.Static("/fs", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot)
	})
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})
	app.Static("/spa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithFS(staticRoot).EnableSPAMode(true)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		client.HTTP().CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}

		for _, mount := range []string{"/fs", "/static", "/spa"} {
			response := client.GetResponse(mount + "?page=2")
			assert.Equal(
				t,
				http.StatusMovedPermanently,
				response.StatusCode,
				"The slashless mount root of %s should redirect rather than serve",
				mount,
			)

			location, locationErr := response.Location()
			assert.Nil(t, locationErr, "The redirect from %s should carry a location", mount)
			assert.Equal(t, mount+"/", location.Path, "It should point at the canonical mount root of %s", mount)
			assert.Equal(t, "page=2", location.RawQuery, "A framework redirect keeps the query it was asked with")

			assert.Contains(
				t,
				client.Get(mount+"/"),
				"Hello world",
				"The canonical mount root of %s is the one that serves",
				mount,
			)
		}
	})
}

// TestStaticSPAModeResolvesDirectories covers where the unreachable directory
// was worst: SPA mode answered the shell with a 200, so a URL that named a real
// directory failed to resolve without anything saying so. What a SPA mount must
// not start doing, now that directories resolve, is enumerate its own bundle.
func TestStaticSPAModeResolvesDirectories(t *testing.T) {
	bundle := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("shell")},
		"docs/index.html":  &fstest.MapFile{Data: []byte("docs index")},
		"assets/app.js":    &fstest.MapFile{Data: []byte("bundled")},
		"assets/vendor.js": &fstest.MapFile{Data: []byte("vendored")},
	}

	app := newTestApp()
	app.Static("/spa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.
			WithFS(bundle).
			EnableSPAMode(true)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Contains(
			t,
			client.Get("/spa/docs/"),
			"docs index",
			"A directory that exists should resolve, not fall through to the SPA shell",
		)
		assert.Contains(
			t,
			client.Get("/spa/no/such/path"),
			"shell",
			"A name that resolves to nothing should still get the SPA shell",
		)

		listing := client.Get("/spa/assets/")
		assert.Contains(t, listing, "shell", "A directory a SPA mount cannot serve should get the shell")
		assert.NotContains(t, listing, "vendor.js", "A SPA mount should not enumerate its own bundle")
	})
}

// TestStaticValidatorFollowsContentWithoutAClock is the reason an embedded file
// is hashed rather than measured. Two builds of a bundle can differ in content
// at identical size — a version bump of the same length — and with no
// modification time to fall back on, a size-derived tag would keep every client
// on the old copy indefinitely.
func TestStaticValidatorFollowsContentWithoutAClock(t *testing.T) {
	etagFor := func(t *testing.T, content string) string {
		t.Helper()

		bundle := fstest.MapFS{"app.js": &fstest.MapFile{Data: []byte(content)}}

		app := newTestApp()
		app.Static("/assets", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
			staticConfig.WithFS(bundle)
		})

		var etag string

		govalintest.Test(t, app, func(client *govalintest.Client) {
			etag = client.GetResponse("/assets/app.js").Header.Get("ETag")
		})

		return etag
	}

	before := etagFor(t, `const version = "1.0.9"`)
	after := etagFor(t, `const version = "1.1.0"`)

	assert.NotEmpty(t, before, "An embedded file should carry a validator despite having no modification time")
	assert.NotEqual(t, before, after, "A same-length change should change the validator")
}

// TestStaticValidatorKeepsRangesResumable pins the reason derived validators are
// strong: net/http requires a strong match for If-Range, so a weak tag would
// turn every resumed download back into a full one.
func TestStaticValidatorKeepsRangesResumable(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		full := readBody(t, client.GetResponse("/static/index.html"))
		etag := client.GetResponse("/static/index.html").Header.Get("ETag")

		request, err := http.NewRequest(http.MethodGet, client.Host+"/static/index.html", nil)
		if err != nil {
			t.Fatalf("failed to build a ranged request: %v", err)
		}

		request.Header.Set("Range", "bytes=0-4")
		request.Header.Set("If-Range", etag)

		partial := client.Do(request)
		assert.Equal(t, 206, partial.StatusCode, "A resume against the served validator should stay ranged")
		assert.Equal(t, full[:5], readBody(t, partial), "A 206 should carry exactly the requested bytes")
	})
}

// TestStaticServesIndexFileDirectly pins a behaviour change: http.FileServer
// used to answer an explicit index.html request with a 301 to the directory,
// costing a second round trip. Serving through Call, the file is simply served.
func TestStaticServesIndexFileDirectly(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		client.HTTP().CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}

		response := client.GetResponse("/static/index.html")

		assert.Equal(
			t,
			200,
			response.StatusCode,
			"An explicit index.html request should be served, not redirected",
		)
		assert.Contains(t, readBody(t, response), "Hello world", "The index file should be the body")
	})
}

func TestStaticFolderPathTraversal(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath("internal/testdata/static")
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		// Encoded "../" segments survive client-side URL normalization and reach
		// the handler as ".." in the request path. They must not be allowed to
		// escape the configured static root and probe/serve files such as the
		// repository's README.md, three levels above internal/testdata/static.
		traversals := []string{
			"/static/%2e%2e/%2e%2e/%2e%2e/README.md",
			"/static/..%2f..%2f..%2fREADME.md",
			"/static/%2e%2e/%2e%2e/%2e%2e/static.go",
		}

		for _, attempt := range traversals {
			response := client.GetResponse(attempt)
			body := readBody(t, response)

			assert.Equal(
				t,
				404,
				response.StatusCode,
				"Traversal attempt %q should not resolve to a file outside the static root",
				attempt,
			)
			assert.NotContains(
				t,
				body,
				"Govalin",
				"Traversal attempt %q must not leak contents of files outside the static root",
				attempt,
			)
		}
	})
}

func TestStaticFolderSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	assert.Nil(t, os.WriteFile(secret, []byte("Govalin secret"), 0o600))

	staticRoot := t.TempDir()
	assert.Nil(t, os.WriteFile(
		filepath.Join(staticRoot, "index.html"),
		[]byte("Hello world"),
		0o600,
	))

	// A symlink is contained by the static root as a *path*, so path arithmetic
	// alone accepts it; only resolving it against the root shows it leaves.
	assert.Nil(t, os.Symlink(secret, filepath.Join(staticRoot, "escape.txt")))
	assert.Nil(t, os.Symlink(outside, filepath.Join(staticRoot, "escape-dir")))

	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath(staticRoot)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		escapes := []string{
			"/static/escape.txt",
			"/static/escape-dir/secret.txt",
		}

		for _, attempt := range escapes {
			response := client.GetResponse(attempt)
			body := readBody(t, response)

			assert.Equal(
				t,
				404,
				response.StatusCode,
				"Symlink %q pointing outside the static root should not resolve",
				attempt,
			)
			assert.NotContains(
				t,
				body,
				"Govalin secret",
				"Symlink %q must not leak contents of files outside the static root",
				attempt,
			)
		}

		assert.Contains(
			t,
			client.Get("/static/index.html"),
			"Hello world",
			"Files genuinely inside the static root should still be served",
		)
	})
}

func TestStaticFolderMissingRoot(t *testing.T) {
	app := newTestApp()
	app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.WithStaticPath(filepath.Join(t.TempDir(), "does-not-exist"))
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Equal(
			t,
			500,
			client.GetStatus("/static/index.html"),
			"A static mount whose folder is missing is a misconfiguration, not a 404",
		)
	})
}

func TestStaticFolderSPAMode(t *testing.T) {
	app := newTestApp()
	app.Static("/staticspa", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
		staticConfig.
			WithStaticPath("internal/testdata/static").
			EnableSPAMode(true)
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		assert.Contains(
			t,
			client.Get("/staticspa/index.html"),
			"Hello world",
			"Should serve index.html from embedded files",
		)
		assert.Contains(
			t,
			client.Get("/staticspa/non/existing/path"),
			"Hello world",
			"Should serve index.html with SPA mode",
		)
		assert.Contains(
			t,
			client.Get("/staticspa/sub/test.html"),
			"Sub hello world",
			"Should serve files if they exist ahead of SPA index.html",
		)
	})
}

// TestStaticInsideRouteFragment covers a static mount registered below one or
// more Route fragments: its host path must include the enclosing fragment so
// files, the canonical mount-root redirect, and directories below the mount
// all resolve the same way as a top-level mount.
func TestStaticInsideRouteFragment(t *testing.T) {
	bundle := fstest.MapFS{
		"index.html":       &fstest.MapFile{Data: []byte("root shell")},
		"x.js":             &fstest.MapFile{Data: []byte("console.log('ok')")},
		"sub/index.html":   &fstest.MapFile{Data: []byte("sub index")},
		"notes/readme.txt": &fstest.MapFile{Data: []byte("notes")},
	}

	app := newTestApp()
	app.Route("/api", func() {
		app.Static("/assets", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
			staticConfig.WithFS(bundle)
		})
	})
	app.Route("/v1/", func() {
		app.Route("/nested/", func() {
			app.Static("/assets", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
				staticConfig.WithFS(bundle)
			})
		})
	})
	app.Route("/docs", func() {
		app.Static("/", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
			staticConfig.WithFS(bundle)
		})
	})
	app.Route("/disk", func() {
		app.Static("/static", func(_ *govalin.Call, staticConfig *govalin.StaticConfig) {
			staticConfig.WithStaticPath("internal/testdata/static")
		})
	})

	govalintest.Test(t, app, func(client *govalintest.Client) {
		for _, mount := range []string{"/api/assets", "/v1/nested/assets", "/docs"} {
			assert.Equal(t, "console.log('ok')", client.Get(mount+"/x.js"), "File below %s should serve", mount)

			root := client.GetResponse(mount + "/")
			assert.Equal(t, http.StatusOK, root.StatusCode, "Canonical root of %s should serve", mount)
			assert.Equal(t, "root shell", readBody(t, root), "Canonical root of %s should serve index.html", mount)
			assert.NotEmpty(t, root.Header.Get("ETag"), "Canonical root of %s should carry a validator", mount)

			assert.Equal(t, "sub index", client.Get(mount+"/sub/"), "Indexed directory below %s should serve", mount)
			assert.Contains(t, client.Get(mount+"/notes/"), "readme.txt", "Directory listing below %s should resolve", mount)
			assert.Contains(t, client.Get(mount+"/notes"), "readme.txt", "Redirect from slashless directory below %s should land on its listing", mount)
		}

		assert.Contains(t, client.Get("/disk/static/"), "Hello world", "Disk mount root inside Route should serve index.html")
		assert.Contains(t, client.Get("/disk/static/sub/test.html"), "Sub hello world", "Disk file inside Route should serve")
		assert.Contains(t, client.Get("/disk/static/sub"), "test.html", "Disk directory redirect inside Route should land on its listing")

		client.HTTP().CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		}

		for _, mount := range []string{"/api/assets", "/v1/nested/assets", "/docs", "/disk/static"} {
			redirect := client.GetResponse(mount + "?page=2")
			assert.Equal(t, http.StatusMovedPermanently, redirect.StatusCode, "Slashless mount root of %s should redirect", mount)

			location, locationErr := redirect.Location()
			assert.Nil(t, locationErr, "Redirect from %s should carry a location", mount)
			assert.Equal(t, mount+"/", location.Path, "Redirect from %s should target its canonical root", mount)
			assert.Equal(t, "page=2", location.RawQuery, "Redirect from %s should keep the query string", mount)
		}

		dirRedirect := client.GetResponse("/api/assets/notes")
		assert.Equal(t, http.StatusMovedPermanently, dirRedirect.StatusCode, "Slashless directory below mount should redirect")
		dirLocation, dirLocationErr := dirRedirect.Location()
		assert.Nil(t, dirLocationErr)
		assert.Equal(t, "/api/assets/notes/", dirLocation.Path, "Directory redirect should point inside the mounted prefix")

		fileRedirect := client.GetResponse("/api/assets/x.js/?page=2")
		assert.Equal(t, http.StatusMovedPermanently, fileRedirect.StatusCode, "File asked for with trailing slash should redirect")
		fileLocation, fileLocationErr := fileRedirect.Location()
		assert.Nil(t, fileLocationErr)
		assert.Equal(t, "/api/assets/x.js", fileLocation.Path, "File redirect should point at the file inside the mounted prefix")
		assert.Equal(t, "page=2", fileLocation.RawQuery)
	})
}
