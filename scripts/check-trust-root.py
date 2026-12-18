#!/usr/bin/env python3
"""Compare la racine de confiance GitHub embarquée à celle du dépôt TUF de GitHub.

Usage : gh attestation trusted-root > roots.jsonl
        python3 scripts/check-trust-root.py roots.jsonl internal/selfupdate/github_trusted_root.json [--write]

Code 0 : à jour. Code 1 : périmée (avec --write, la copie embarquée est remplacée par la
racine à jour, mise en forme comme elle). L'agent vérifie l'attestation de chaque release
avec la copie embarquée : une copie périmée fait refuser toute release signée par la
nouvelle autorité (self-update : « pkcs7: No certificate for signer »).
"""
import json
import sys


def main() -> int:
    args = [a for a in sys.argv[1:] if not a.startswith("--")]
    write = "--write" in sys.argv[1:]
    if len(args) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    roots = [json.loads(line) for line in open(args[0]) if line.strip()]
    # Une ligne par instance (Sigstore public, GitHub) ; on garde celle de GitHub.
    gh = [r for r in roots if r.get("certificateAuthorities") and
          all(ca.get("uri") == "fulcio.githubapp.com" for ca in r["certificateAuthorities"])]
    if len(gh) != 1:
        print("::error::racine de GitHub introuvable dans gh attestation trusted-root")
        return 1
    embedded = json.load(open(args[1]))
    if gh[0] == embedded:
        print("racine embarquée à jour :", len(embedded["certificateAuthorities"]), "autorités")
        return 0
    if write:
        with open(args[1], "w") as f:
            json.dump(gh[0], f, indent=1)
            f.write("\n")
    print("::error title=Racine de confiance périmée::GitHub a changé sa racine de confiance. "
          "Remplacer internal/selfupdate/github_trusted_root.json par celle du workflow "
          "« Racine de confiance GitHub » (artefact github-trusted-root) et publier une version "
          "de l'agent : les agents installés refusent toute release signée par la nouvelle autorité.")
    return 1


if __name__ == "__main__":
    sys.exit(main())
