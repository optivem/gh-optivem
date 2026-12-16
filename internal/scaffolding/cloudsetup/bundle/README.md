# Bundled cloud setup

scripts/bundle-cloud-setup.sh fills this directory at build time with shop's
GCP setup files named in ../files.txt; the gh-optivem binary embeds it and
`gh optivem cloud setup|teardown|domains` runs it. Only this README is
committed.
