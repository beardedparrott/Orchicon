package mediatype

import "testing"

func TestIsFileAllowList(t *testing.T) {
	allowed := []string{
		"text/plain",
		"text/markdown",
		"text/csv; charset=utf-8",
		"application/pdf",
		"application/pdf; charset=binary",
		"application/zip",
		"application/json",
		"application/gzip",
		"application/x-gzip",
		"application/x-tar",
		"application/octet-stream",
		"APPLICATION/PDF",
		"  application/zip  ",
	}
	for _, m := range allowed {
		if !IsFile(m) {
			t.Errorf("IsFile(%q) = false, want true", m)
		}
	}
	refused := []string{
		"",
		"image/png",
		"image/jpeg",
		"application/x-msdownload",
		"application/x-httpd-php",
		"audio/mpeg",
		"text/html; charset=utf-8", // text/* IS allowed... this one must actually pass
	}
	for _, m := range refused {
		want := m == "text/html; charset=utf-8"
		if got := IsFile(m); got != want {
			t.Errorf("IsFile(%q) = %v, want %v", m, got, want)
		}
	}
}

func TestFileExt(t *testing.T) {
	cases := []struct{ mime, want string }{
		{"application/pdf", ".pdf"},
		{"application/zip", ".zip"},
		{"application/json", ".json"},
		{"application/gzip", ".gz"},
		{"application/x-gzip", ".gz"},
		{"application/x-tar", ".tar"},
		{"application/octet-stream", ".bin"},
		{"text/plain", ".txt"},
		{"text/plain; charset=utf-8", ".txt"},
		{"", ".bin"},
		{"application/x-msdownload", ".bin"},
	}
	for _, c := range cases {
		if got := FileExt(c.mime); got != c.want {
			t.Errorf("FileExt(%q) = %q, want %q", c.mime, got, c.want)
		}
	}
}