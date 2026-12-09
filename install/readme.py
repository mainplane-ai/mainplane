"""Write the npm and PyPI package READMEs from the repo README.md.

npm and PyPI show no <picture> dark variant and resolve no repo-relative
links, so each <picture> becomes its light <img> and relative links point
at GitHub. Run from the repo root: python3 install/readme.py
"""

import re

REPO = "https://github.com/mainplane-ai/mainplane/blob/main/"
NOTE = """
# The {name} package

This package runs the `mainplane` CLI. Its first run downloads the release binary for your machine from dl.mainplane.ai, checks it against the release's SHA256SUMS, and caches it.

```shell
{run} mainplane --help
```
"""

text = open("README.md", encoding="utf-8").read()
text = re.sub(r"<picture>.*?(<img .*?>).*?</picture>", r"\1", text, flags=re.S)
text = re.sub(r"\]\((?!https?:|#|mailto:)([^)]+)\)", lambda m: "](" + REPO + m[1] + ")", text)
assert "<picture" not in text and "](docs/" not in text
for path, name, run in [("install/npm/README.md", "npm", "npx"), ("install/pypi/README.md", "PyPI", "uvx")]:
    open(path, "w", encoding="utf-8", newline="\n").write(text.rstrip() + "\n" + NOTE.format(name=name, run=run))
