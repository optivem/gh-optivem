# Bundled assets

`mermaid.min.js` is Mermaid 11.17.2, the single-file UMD build, embedded into
the binary (`go:embed`) so an offline page (`htmlview.Page.Offline`, the run
view of `gh optivem run view`) draws its diagrams with no network access
(optivem/gh-optivem#512).

- Version: 11.17.2 (the `mermaid@11` major the CDN URL `htmlview.MermaidURL` names)
- Source: https://cdn.jsdelivr.net/npm/mermaid@11.17.2/dist/mermaid.min.js
- SHA-256: 581ed7d74bd9048d0e3a91363927d72ef22942d7722546b27f7cc29e35390eb8
- License: MIT (Mermaid); its bundled dependencies keep their own notices inside the file.

To update it, download the new pinned build the same way (download only),
replace the file, and update the version, URL and hash above.
