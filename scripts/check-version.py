#!/usr/bin/env python3
"""Contrôle la version demandée au workflow « Nouvelle version » et affiche son étiquette.

    python3 scripts/check-version.py VERSION BRANCHE ÉTIQUETTES CONTENUES

ÉTIQUETTES : fichier des étiquettes v* du dépôt, une par ligne ; CONTENUES : celles que la
branche contient (git tag --merged HEAD). Règles :

  forme          X.Y.Z, ou une préversion X.Y.Z-alpha.N, -beta.N, -rc.N (N à partir de 1) :
                 les seules que self-update sait lire et classer ;
  main           plus grande que toutes les étiquettes. Une stable publiée de main pendant une
                 beta plus élevée embarquerait le code de la beta : elle part de release/X.Y ;
  release/X.Y    correctif stable X.Y.Z, plus grand que la dernière stable ; la branche ne doit
                 contenir aucune étiquette plus élevée (branche créée depuis main, par exemple).

Code 1 et message sur la sortie d'erreur en cas de refus.
"""
import re
import sys

NUM = r"(0|[1-9][0-9]*)"
FORM = re.compile(rf"v?{NUM}\.{NUM}\.{NUM}(?:-(alpha|beta|rc)\.([1-9][0-9]*))?")
# Étiquettes en place : tout suffixe SemVer, pour ne jamais en ignorer une.
TAG = re.compile(rf"v{NUM}\.{NUM}\.{NUM}(?:-([0-9A-Za-z.-]+))?")
SERIES = re.compile(rf"release/{NUM}\.{NUM}")


class Refused(Exception):
    pass


def key(tag):
    """Clé d'ordre SemVer d'une étiquette ; None si ce n'en est pas une."""
    m = TAG.fullmatch(tag)
    if not m:
        return None
    core = tuple(int(m.group(i)) for i in (1, 2, 3))
    if m.group(4) is None:
        return core + (1, ())
    ids = tuple((0, int(p), "") if p.isdigit() else (1, 0, p) for p in m.group(4).split("."))
    return core + (0, ids)


def check(version, branch, tags, merged):
    """Étiquette à poser, ou Refused."""
    version = version.strip()
    m = FORM.fullmatch(version)
    if not m:
        raise Refused(f"version « {version} » invalide : attendu X.Y.Z, X.Y.Z-alpha.N, X.Y.Z-beta.N ou X.Y.Z-rc.N")
    tag = "v" + version.removeprefix("v")
    new, pre = key(tag), m.group(4) is not None
    known = sorted((k, t) for t in tags if (k := key(t)))
    if tag in tags:
        raise Refused(f"l'étiquette {tag} existe déjà")

    if branch == "main":
        if known and new <= known[-1][0]:
            hint = "" if pre else f" ; un correctif stable se publie depuis release/{m.group(1)}.{m.group(2)}"
            raise Refused(f"{tag} n'est pas plus grande que la dernière étiquette {known[-1][1]}{hint}")
        return tag

    s = SERIES.fullmatch(branch)
    if not s:
        raise Refused(f"à lancer sur main ou sur release/X.Y (lancé sur {branch})")
    if pre:
        raise Refused(f"{tag} : une préversion se publie depuis main, pas depuis {branch}")
    if s.groups() != m.group(1, 2):
        raise Refused(f"{tag} n'est pas de la série de {branch}")
    stables = [(k, t) for k, t in known if k[3] == 1]
    if stables and new <= stables[-1][0]:
        raise Refused(f"{tag} n'est pas plus grande que la dernière stable {stables[-1][1]}")
    above = sorted((k, t) for t in merged if (k := key(t)) and k > new)
    if above:
        raise Refused(f"{branch} contient {above[-1][1]}, plus élevée que {tag} : créer la branche sur la dernière étiquette de la série")
    return tag


def read(path):
    with open(path, encoding="utf-8") as f:
        return f.read().split()


if __name__ == "__main__":
    if len(sys.argv) != 5:
        sys.exit(__doc__)
    try:
        print(check(sys.argv[1], sys.argv[2], read(sys.argv[3]), read(sys.argv[4])))
    except Refused as e:
        sys.exit(str(e))
