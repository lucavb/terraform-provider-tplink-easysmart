# Research artifacts

Scripts and notes for reverse-engineering the TL-SG108PE config backup and Web UI.

**Do not commit live switch output.** Collector scripts write under `research/wip/` by
default (gitignored). Override with `TPLINK_EASYSMART_OUTPUT_DIR` if needed.

Downloaded config backups (`config_back.cgi`) belong in `research/wip/` as well — only
anonymized bytes should be promoted into `internal/client/parser/testdata/`.
