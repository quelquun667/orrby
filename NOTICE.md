# Notices

Orrby is licensed under the AGPL-3.0 (see `LICENSE`). It also ships the
third-party material below.

## The list of the most used passwords

`internal/auth/common-passwords.txt` is embedded in the binary: an account's
password that is in this list is refused (see `docs/accounts.md`). It is built
from two lists.

- **SecLists**, `Passwords/Common-Credentials/100k-most-used-passwords-NCSC.txt`,
  at commit `1a7bb9127eca9e6ff2fc0301c597fe6e16a0cb56`
  (https://github.com/danielmiessler/SecLists). SecLists is
  Copyright (c) 2018 Daniel Miessler, MIT License, quoted in full below. The
  passwords of this file come from the UK's National Cyber Security Centre
  (NCSC), through SecLists. Contains public sector information licensed under
  the Open Government Licence v3.0.
  https://www.nationalarchives.gov.uk/doc/open-government-licence/version/3/
- **Richelieu**, by Maxime Alay-Eddine and Paul Barbaste
  (https://github.com/tarraschk/richelieu), `french_passwords_top20000.txt`, at
  commit `ebcc19c848bf22caa0903f98b7dccc0ac3d7a775`.
  Licensed under the Creative Commons Attribution 4.0 International License
  (CC BY 4.0): https://creativecommons.org/licenses/by/4.0/
  The material is provided without warranties: see the disclaimer of
  warranties (section 5) of the license,
  https://creativecommons.org/licenses/by/4.0/legalcode

`internal/auth/common-passwords.txt` is a work built from these lists. It
stays under their licenses (the Open Government Licence v3.0 and CC BY 4.0 for
the entries that come from them, and the MIT License of SecLists), not under
the AGPL-3.0 of Orrby; the AGPL-3.0 covers the rest of Orrby.

The license of SecLists:

```text
MIT License

Copyright (c) 2018 Daniel Miessler

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

### What was changed

The two lists were merged, then:

- filtered: only the entries of 8 characters or more, made of printable ASCII
  characters, are kept;
- put in lower case;
- deduplicated;
- sorted by bytes.

The result has 48,540 lines, and its SHA-256 is
`6afd474112da5e35ed53d97efada6be9cdffd1944b13d6937580008db40cf42a`.

### How to build it again

```sh
curl -fsSL -o ncsc100k.txt https://raw.githubusercontent.com/danielmiessler/SecLists/1a7bb9127eca9e6ff2fc0301c597fe6e16a0cb56/Passwords/Common-Credentials/100k-most-used-passwords-NCSC.txt
curl -fsSL -o fr20k.txt https://raw.githubusercontent.com/tarraschk/richelieu/ebcc19c848bf22caa0903f98b7dccc0ac3d7a775/french_passwords_top20000.txt
python3 -I gen_liste.py common-passwords.txt ncsc100k.txt fr20k.txt
sha256sum common-passwords.txt
```

`gen_liste.py`:

```python
# Build common-passwords.txt: the entries of 8 characters or more of the two
# lists, printable ASCII only, lower case, sorted by bytes, each once.
import sys
out = set()
for path in sys.argv[2:]:
    for raw in open(path, "rb").read().split(b"\n"):
        line = raw.rstrip(b"\r")
        if len(line) < 8 or any(c < 0x20 or c > 0x7e for c in line):
            continue
        out.add(line.lower())
open(sys.argv[1], "wb").write(b"".join(x + b"\n" for x in sorted(out)))
print(len(out), "entries")
```
