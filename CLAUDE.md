# CLAUDE.md — kura-agent

Agent de sauvegarde planifiée vers un bucket S3 (Wasabi), écrit en Go, pour Windows, Linux
(Ubuntu, Debian 12) et macOS. Il enveloppe `aws s3 sync` avec un garde-fou contre les suppressions massives,
lance des préparations avant les jobs (archive zip, exports de bases, volumes Docker, chiffrement
gpg/age), garde les secrets dans un coffre système, envoie un bilan (healthchecks.io ou webhook),
restaure depuis le bucket et se met à jour seul. Une icône par session de l'utilisateur existe
sous Windows. Le **README est la documentation de référence** (commandes, configuration, fichiers
sur la machine, codes de sortie) : il se met à jour dans le même commit que le code qu'il décrit,
tableau « État d'avancement » et section « Organisation du code » compris.

## Commandes

```sh
go test ./...                          # ou make test
go test -race -count=1 ./...           # ce que lance la CI
KURA_DATA_DIR=$(mktemp -d) go run ./cmd/kura-agent validate --offline --config configs/example-linux.yaml
go run ./cmd/kura-agent help
```

`KURA_DATA_DIR` remplace `C:\ProgramData\Kura` (ou son équivalent) ; `KURA_DEV=1` autorise hors
Windows les remplaçants non sûrs (secrets en clair, etc.), jamais en production. `run` a besoin de
la CLI AWS et de sources qui existent (`validate` refuse un chemin absent, code 3).

Avant de pousser, reproduire le job Linux de `.github/workflows/ci.yml` :

```sh
go mod tidy -diff && go mod verify
test -z "$(gofmt -l .)"
go vet ./... && GOOS=windows GOARCH=amd64 go vet ./... && GOOS=darwin GOARCH=arm64 go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...   # avec la toolchain du go.mod (GOTOOLCHAIN=go1.27.x)
go test -race -count=1 ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /dev/null ./cmd/kura-agent   # idem darwin/arm64, linux/amd64
```

La CI lance aussi les tests sur un vrai Windows, macOS (arm64 et Intel auto-hébergé), le paquet
deb installé puis purgé, et les essais contre de vrais services (voir Tests). Elle fait foi :
le code `*_windows.go` ne se teste pas ici.

## Arborescence

- `cmd/kura-agent/` : ligne de commande (`run`, `validate`, `install`, `config apply|edit`,
  `restore`, `self-update`, `import`, `credentials`, `tray`…). Un seul `main` ; Windows compile aussi
  `kura-agentw.exe` (`-H=windowsgui`).
- `pkg/config/` : format YAML, `credential:<nom>`, validation (positions ligne/colonne).
- `pkg/pack/` : paquet `.kura` chiffré (scellé ailleurs, ouvert par `import` et `install --package`) ;
  secret `ed25519` (clé de signature des certificats de PRA) et paquet `signing_key`.
- `internal/runner/` : orchestration d'une exécution, préparations, codes de sortie.
- `internal/awscli/` : commandes `aws s3 sync`, lecture de leur sortie. `internal/awsinstall/` :
  installation de la CLI AWS (signature Amazon, PGP, pkg notarisé).
- `internal/guard/` : comptage des sources, seuils du garde-fou, liens dans les sources.
- `internal/prepare/` : préparations (outils vérifiés, zone `staging`, zip, `db_export`,
  `docker_volume`, `system`, gpg, age). `internal/docker/` : API Docker Engine par socket Unix.
- `internal/restore/` : versions du bucket (SDK AWS), état à une date, écriture confinée.
- `internal/sysrestore/` : `restore --system` (Linux) : archive du système lue en entier à blanc puis
  extraite, propriétaires par nom, ACL, manifeste des droits. Commande : `cmd/kura-agent/restore_system_linux.go`.
- `internal/verify/` : test de restauration (`kura-agent verify`, EVO-04) : échantillon relu
  depuis le bucket, ETag, source, contrôles des préparations, `verify.json`, `verifications.jsonl`.
- `internal/certificate/` : certificat de PRA (EVO-22) : RPO tiré de `internal/history`, RTO,
  périmètre, signature par la clé `pra-signing` du coffre, dossier `certificates` (24 derniers).
- `pkg/pra/` : format `kura-pra` v1 du certificat, signature et vérification Ed25519 (importé par kura-ctl).
- `internal/report/` : bilan healthchecks/webhook, file d'attente `pending`.
- `internal/state/` : `status.json`, `history.jsonl` (`logging.history_days`), quarantaine, suspension
  (`suspend.json`, journal `suspensions.jsonl`).
- `internal/history/` : bilan d'une période tiré de `history.jsonl` (`kura-agent history`, réutilisé
  par l'icône et les évolutions à venir).
- `internal/selfupdate/` : releases GitHub, attestation vérifiée (sigstore-go), remplacement, retour.
- `internal/confedit/` : différences, secrets en clair, copies `.bak`, exclusions.
- `internal/creds/` : coffre (DPAPI, systemd-creds, trousseau macOS).
- `internal/schedtask/` (Windows), `internal/systemd/` (Linux), `internal/launchd/` (macOS) : planification.
- `internal/setup/`, `internal/secdir/` : installation, ACL, dossiers protégés.
- `internal/tray/`, `internal/ipc/` : icône Windows et canal `run` ↔ icône.
- `internal/platform/` : tableau de ce qui est pris en charge par système.
- `internal/execx`, `lock`, `paths`, `procs`, `diskfree` : sous-processus, verrou, emplacements,
  processus, espace libre.

## Règles à ne pas casser

- **Liens et jonctions jamais suivis.** Liens des sources passés en exclusion à `aws`
  (`TestLinksInSourceAreExcluded`) ; lien apparu pendant la synchro → job en erreur et préfixe en
  quarantaine (`TestLinkAppearingDuringSyncIsQuarantined`, `internal/state/quarantine.go`).
  Copies et restaurations via `os.Root` (`internal/prepare/collect.go`, `encrypt.go`,
  `internal/restore/dest.go` ; `TestDestRefusesLinks`, `TestDestRefusesJunction`,
  `TestCopyOneNeverLeavesSource`). Dossiers de l'agent : `internal/secdir` refuse un point de reparse.
- **Outils lancés par chemin absolu, jamais par le PATH.** `tools.*` validé dans
  `pkg/config/validate.go` ; avant usage, `prepare.CheckTool` exige un fichier ordinaire dont ni lui
  ni ses parents ne sont modifiables hors administrateurs/root (`TestCheckToolRefusesUserWritable`).
  La CLI AWS est cherchée d'abord à son emplacement officiel (`awsinstall.Find`).
- **Aucun secret en clair.** Clés AWS, jetons, mots de passe des bases : seulement
  `credential:<nom>` (`validate.go`, `TestCredentialRefs`, `TestPlainSecrets`). Coffre :
  DPAPI machine (Windows), systemd-creds dans `/etc/credstore.encrypted/kura.<nom>` importés par
  `ImportCredential=kura.*`, ou avant systemd 254 (Debian 12) déclarés un par un dans
  `kura-sync.service.d/kura-credentials.conf`, réécrit à chaque changement du coffre
  (`creds.Store.OnChange`, `systemd.SyncCredentials`) (Linux, `internal/creds/systemdcreds.go`). Chiffrement : clés publiques
  seulement, une clé privée gpg ou age est refusée (`pkg/config/encryption.go`). Le journal ne contient jamais
  l'environnement AWS (`TestAWSEnvReachesEveryCallButNotTheLogs`) ; la restauration depuis
  l'icône ne sert jamais les secrets de l'agent (`TestServeNeverServesAgentSecrets`).
- **Archive du système jamais en clair** (EVO-24) : une préparation `system` n'existe que chiffrée par
  age, au fil de la lecture (`TestSystemValidation`, `TestSystemArchive`) ; coffre et dossiers de
  l'agent exclus quoi que dise `paths` (`TestSystemExclusions`) ; aucun chemin d'une entrée dans le
  bilan (`TestSystemUnreadable`, `TestSystemRightsUnreadable`).
- **Restauration du système** (EVO-24) : rien n'est écrit avant d'avoir relu toute l'archive et le
  manifeste (`TestArchiveRefused`, `TestManifest`) ; aucun lien suivi, chaque dossier ouvert depuis son
  parent (`TestExtractNeverFollowsLinks`) ; un fichier remplacé est toujours gardé en `.kura-avant`, jamais
  écrasé (`TestExtract`) ; nom de la machine retapé même avec `--yes` (`TestRestoreSystemRefusals`) ; clé
  privée age jamais écrite, copies téléchargées toujours chiffrées (`TestRestoreSystemInPlace`).
- **Garde-fou.** Source absente = erreur, jamais une suppression
  (`TestMissingSourceIsAnErrorNotADeletion`) ; revérifié avant chaque nouvelle tentative ;
  `--force-deletes` ne force jamais une source vide (`internal/runner/runner_test.go`).
- **API publique de `pkg/`.** `pkg/config`, `pkg/pack` et `pkg/pra` sont importés par d'autres modules :
  ne pas renommer ni retirer un symbole exporté sans nécessité.
- **Pour la console.** kura-ctl lit les formats de `pkg/` avec le code de la série de son `go.mod`, et
  reprend chaque release de kura-agent dans sa version suivante. Toute PR qui touche `pkg/`, les options
  de `restore` ou `import`, ou le sens d'un réglage (une valeur qui donne désormais un autre résultat)
  ajoute à sa description une section « Pour la console » : champs ajoutés, retirés ou changés, et ce
  que kura-ctl doit en faire (modèle de départ, règles, page ou PDF du certificat, rapport). « Rien »
  si rien ne change pour la console. Reprendre ces sections dans les notes de la release.
- **Format `.kura`** (`pkg/pack/pack.go`) : `kura-pack` v1, PBKDF2-SHA256 + AES-256-GCM, en-tête en
  données authentifiées (`TestTamperedHeaderRejected`). Tout changement garde la lecture de la v1.
- **Format de configuration.** `version: 1` seule acceptée, champ inconnu refusé
  (`KnownFields`, `TestUnknownFieldIsRejected`). Après une mise à jour, la nouvelle version relit
  la configuration installée et revient en arrière si elle la refuse (`finishUpdate`) : renommer
  ou retirer un champ casse les postes existants.
- **Bilans** (`internal/report/webhook.go`) : HTTPS seulement, redirections non suivies ; avec HMAC,
  `X-Kura-Signature: sha256=…` sur `<timestamp>.<corps>` et le jeton ne voyage pas
  (`TestWebhookPayloadTokenAndSignature`, `TestRedirectNotFollowed`, `TestResolvedURLMustBeHTTPS`).
- **Mise à jour par attestation.** `self-update` n'accepte qu'une release dont l'attestation GitHub
  se vérifie avec la racine embarquée `internal/selfupdate/github_trusted_root.json`
  (`TestVerifyReleaseBundle`, `TestTamperedAttestation`, `TestOtherTrustRootRefused`). Cette racine
  est comparée chaque lundi par `.github/workflows/trust-root.yml`.
- **Canaux de mise à jour** (EVO-42) : le canal vient du suffixe du tag (`-alpha.N`, `-beta.N`,
  `-rc.N`), couvert par l'attestation ; le drapeau « pre-release » de GitHub, modifiable, doit
  seulement concorder. Aucun canal n'assouplit l'attestation, et un poste sans `update.channel`
  fait les mêmes requêtes qu'avant (`TestReleaseByChannel`, `TestCheckPrereleaseWithoutAttestation`).
  Revenir à une version plus ancienne (`--to-stable`, `--rollback`) passe d'abord par sa relecture de
  la configuration (`TestSelfUpdateToStable`, `TestSelfUpdateRollbackChecksConfig`).
- **Codes de sortie de `run`** (0 OK, 1 avertissement, 2 erreur, 3 configuration, 4 déjà en cours,
  5 garde-fou, 6 annulée) : constantes `internal/runner/runner.go`, table du README. Ne pas les
  renuméroter.
- **Fichiers d'état** (`status.json`, `history.jsonl`, `docker-paused.json`…) : réécrits par
  `state.WriteAtomic` et relus par la version suivante après une mise à jour : ajouter des
  champs, ne pas en renommer. `docker-paused.json` sert à dégeler les conteneurs après un arrêt
  brutal (`TestRecoverPaused`, `TestDockerRecoveryAtStart`).
- **Par système.** Un fichier par système (`*_windows.go`, `*_linux.go`, `*_darwin.go`,
  `*_unix.go`, `*_other.go`). Une fonction ajoutée ou portée se déclare dans `internal/platform`
  (`TestSupportTable`) et dans le tableau du README ; hors prise en charge, la commande s'arrête
  au départ avec la liste de ce qui manque. `docker_volume`, `system` : Linux seul ; `tray`, `pre_tasks`,
  export SQL Server : Windows seul.

## Tests

Pas de réseau ni de vrai service dans `go test ./...`. Faux existants, à étendre plutôt qu'à doubler :
- `internal/runner/runner_test.go` : `newBench`, `fakeAWS` (sortie et codes de la CLI), `fakeProcs`,
  `fakeReporter` ; `fakeZip` et `fakeEngine` dans `prepare_test.go` et `docker_test.go` ;
- S3 : `httptest` qui répond en XML S3 (`internal/restore/s3_test.go`) ;
- GitHub : `fakeGitHub` + `internal/selfupdate/testdata` (release et attestations réelles v0.8.2) ;
- webhook/healthchecks : `newServer` (`internal/report/report_test.go`) ;
- Docker : faux Engine sur socket Unix (`internal/docker`, `internal/prepare/docker_test.go`) ;
- bases, gpg : `fakeDB`, `fakeGPG` ; systemd-creds, trousseau : `fakeCreds`, `fakeSecurity` ;
- installation : `fakeSys` (`cmd/kura-agent/install_test.go`).

Essais contre de vrais services, sautés sans leurs variables (lancés par la CI) :
`KURA_TEST_DB=1` + `KURA_TEST_PG_*`, `KURA_TEST_MYSQL*` (`TestPostgresRealExport`,
`TestMySQLRealExport`), `KURA_TEST_SQLCMD`/`KURA_TEST_SQL_INSTANCE` (Windows,
`TestSQLServerRealExport`), `KURA_TEST_GPG`, `KURA_TEST_AGE` (`TestGPGRealEncrypt`,
`TestAgeRealDecrypt`), `KURA_DOCKER_TEST=1` en root avec `KURA_DOCKER_WRITER` et `KURA_DOCKER_PG`
(`TestDockerReal*`), `KURA_TEST_SYSTEM=1` en root (`TestSystemRealTar`),
`KURA_TEST_SYSTEM=save` puis `restore` dans deux conteneurs jetables (`TestSystemRealRestore`). `realZip` et `needSystemdAnalyze` échouent au lieu de sauter quand `CI` est défini.

## Conventions

- Français : commentaires, messages affichés, README, commits et titres de PR.
- Commits : `deps:` (modules Go) et `ci:` (actions, workflows) comme Dependabot ; sinon
  `<domaine> : <description>` (`confedit : …`, `tests : …`) ou un titre de lot
  (« Préparations, lot 3 : … »). Fusion en squash, numéro de PR en suffixe.
- README mis à jour avec le code (voir plus haut) ; l'aide de `kura-agent help` est dans `cmd/kura-agent/main.go`.
- Licences tierces : aucun fichier de licences tierces dans le dépôt pour l'instant
  (`packaging/deb/copyright` ne cite que le projet).
- Toolchain : `go 1.27.3` (minimum exigé par sigstore-go 1.4.2) et `toolchain go1.27.x` dans `go.mod` ; la ligne `toolchain` suit le
  dernier correctif de sécurité de Go (commit `deps:` dédié). `govulncheck` doit passer (CI et release).

## Publication

1. CI verte sur `main`, README à jour.
2. Étiquette `vMAJEUR.MINEUR.CORRECTIF` (préversion : suffixe `-alpha.N`, `-beta.N` ou `-rc.N`, aucun autre) sur `main`, posée par le
   workflow « Nouvelle version » (`.github/workflows/version-tag.yml` : Actions › Run workflow sur
   `main`, version supérieure à toutes les étiquettes ; pendant une beta, un correctif stable part
   d'une branche `release/X.Y` créée sur la dernière stable ; règles dans `scripts/check-version.py`,
   essais dans `scripts/test-check-version.py` ; il attend la CI verte du dernier commit, pose
   l'étiquette et lance la publication) ou poussée à la main. `.github/workflows/release.yml`
   relance tests et govulncheck, construit Windows (zip + exe, signé
   si `WINDOWS_SIGNING_CERT`), deb amd64/arm64 (installé puis purgé), archives macOS, `SHA256SUMS`,
   publie la release, puis exige qu'elle soit immuable et attestée (sinon `self-update` la refuse).
   Le workflow peut aussi être relancé à la main (`workflow_dispatch`) sur une étiquette existante.
3. **Une session Claude ne peut pas pousser d'étiquette** ni supprimer une branche distante
   (refusés par le proxy). Elle publie par le workflow « Nouvelle version »
   (`gh api repos/E-C-G/kura-agent/actions/workflows/version-tag.yml/dispatches -f ref=main
   -f 'inputs[version]=0.23.0'`) quand l'utilisateur le demande, ou indique la version à
   publier pour qu'il pousse l'étiquette (`git tag v0.23.0 && git push origin v0.23.0`).

Accès GitHub depuis une session Claude : `gh api` (REST) seulement, GraphQL indisponible.
