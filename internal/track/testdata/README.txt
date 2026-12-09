Fixtures for resolver_test.go, served by fake-yt-dlp.
shortcut: fixture not from real yt-dlp output, replace with a real capture
(all *.json here are hand-written from yt-dlp's documented -J fields; sc_*.json
format_id names in particular are unverified, capture real ones with
`yt-dlp --ignore-config --no-playlist --flat-playlist --skip-download -J -- <url>`).
