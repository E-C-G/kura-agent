# kura-agent

[![CI](https://github.com/E-C-G/kura-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/E-C-G/kura-agent/actions/workflows/ci.yml)

Agent de sauvegarde Windows vers Wasabi : un wrapper de `aws s3 sync` lancé par une tâche
planifiée, avec garde-fou contre les suppressions massives, fermeture d'Outlook,
journaux et état lisible par l'icône de notification.

Console d'administration associée : [E-C-G/kura-ctl](https://github.com/E-C-G/kura-ctl).

## État d'avancement

| Étape | Contenu | État |
| --- | --- | --- |
| 1 | `pkg/config` : format YAML, `${PROFILE:compte}`, validation | **fait** |
| 2 | `kura-agent run` sans interface : garde-fou, nouvelles tentatives, codes de sortie, `status.json`, journaux | **fait** |
| 3 | Bilan vers healthchecks.io ou un webhook (Make, n8n…), coffre de secrets `credentials` | **fait** |
| 4 | `install` / `uninstall` : tâche `\Kura\Sync` sous SYSTEM, ACL, clés Wasabi dans le coffre | **fait** |
| 5 | Icône par session : état, préavis et fermeture douce d'Outlook, relance, annulation, suspension | **fait** |
| 5 bis | `import` : clé d'un paquet `.kura` préparé par la console kura-ctl | **fait** |
| 5 ter | `install --package` : poste installé en une fois depuis un paquet de la console, CLI AWS comprise | **fait** |
| 6 | Restauration : historique, état à une date (lot 1), vers un dossier à part, journal, bilan (lot 2), en place (lot 3), depuis l'icône pour ses propres fichiers (lot 4) | **fait** |
| 7 | `self-update` : recherche et vérification de l'attestation GitHub, installation, retour arrière, icône | **fait** |
| 8 | Préparations avant les jobs : archive zip (lot 1) ; exports de bases (lot 2), chiffrement gpg et age (lot 3) | **fait** |
| 9 | Volumes Docker (`docker_volume`, Linux) : gel des conteneurs, archive, reprise après un arrêt brutal (lot 1) ; console (lot 2) | lot 1 **fait** |
| 10 | Modifier la configuration installée : `config apply`, éditeur de l'icône après l'invite UAC (lot 1) ; aides (exclure un fichier en échec, simulation, listes ancrées partagées) (lot 2) | **fait** |
| 11 | Bilan plus complet (EVO-19) : durées, phases, tentatives, gel Docker, pré-tâches, prochaine exécution, schéma 2 du webhook (lot 1) ; machine, espace libre et seuil, `include_machine` (lot 2) ; icône : fenêtre de détails, état orange sous le seuil d'espace libre, durée dans le menu (lot 3) | **fait** |
| 12 | Historique (EVO-20) : `kura-agent history` (résumé de la période, jobs, préparations, exécutions, `--json`), `logging.history_days` (lot 1) ; onglet « 30 derniers jours » de la fenêtre de détails de l'icône (lot 2) | **fait** |
| 13 | Test de restauration (EVO-04) : `kura-agent verify`, section `verify`, échantillon, tailles et ETag, comparaison à la source, `verify.json`, `verifications.jsonl`, bilan et `verify_finished` (lot 1) ; contrôles des préparations (zip, PostgreSQL, MySQL et MariaDB, SQL Server, Docker, gpg, age) et fraîcheur (lot 2) ; test lancé par `run` quand il est dû, `status`, `history`, fenêtre de détails de l'icône (lot 3) | **fait** |
| 14 | Repérage d'une désactivation (EVO-31) : suspension, reprise, désinstallation, configuration modifiée (avec `config apply`, `install` ou hors de Kura) signalées tout de suite à la destination du bilan, en alerte quand la sauvegarde est coupée ou affaiblie ; message webhook `protection_changed` | **fait** |
| 15 | Fréquence et filtre par job (EVO-01) : `include`, `every`, `days`, résultat `not_due`, `run --all`, retard par job, schéma 3 du webhook | **fait** |
| 16 | Certificat de PRA (EVO-22) : clé de signature Ed25519 du poste remise par le paquet `.kura` (secret `ed25519`, paquet « clé de signature seule »), format `kura-pra` v1 (`pkg/pra`), `verify --certificate` et `verify.certificate`, `kura-agent certificate`, RPO et RTO, bilan (lot 1) ; import, PDF et alertes dans la console kura-ctl (lots 2 à 4) | lot 1 **fait** |
| 17 | Durcissements (EVO-37 à 41) : test de restauration sans « ok » sans fichier relu ni quarantaine lue, certificat signé à la fin du test seulement, contenu non relu signalé ; écritures qui ne suivent jamais un lien dans les dossiers de l'agent ; suspension toujours signalée, affaiblissements complétés, canal de l'icône réservé à l'agent ; noms de bases, adresses internes du bilan, CLI AWS hors PATH, recompte du garde-fou, numéro du certificat, `KURA_DEV` sous root, simulation de l'éditeur, actions épinglées | **fait** |
| 18 | Clichés VSS sous Windows (EVO-06) : section `vss`, sources des jobs lues dans un cliché sans writers pris juste avant la synchronisation (second jeu après la pré-tâche), chemins d'origine dans tout ce qui s'affiche, lecture directe et avertissement si le cliché est impossible, `snapshot` au bilan et schéma 4 du webhook, `kura-agent vss test`, contrôles de `validate` (lot 1) ; préparations `zip`, `gpg` et `age` lues dans le même jeu que les jobs (lot 2) ; modèle Windows et page du poste dans la console kura-ctl (lot 3) | lots 1 à 3 **faits** |
| 19 | Canal de mise à jour (EVO-42) : `update.channel` (`stable`, `beta`, `pre-release`), versions `-alpha.N`, `-beta.N`, `-rc.N`, `self-update --channel`, canal affiché par `status` et l'icône, publication des préversions et correctif stable depuis `release/X.Y` (lot 1) ; `self-update --to-stable`, configuration relue par la version visée avant une descente ou un `--rollback` (lot 2) ; choix du canal dans la console kura-ctl (lot 3) | lots 1 et 2 **faits** |
| 20 | Mise en veille pendant une sauvegarde : veille automatique bloquée pendant `run` sous Windows, reprise au réveil sans perdre de tentative, veille signalée au bilan | **fait** |
| 21 | Mode système Linux (EVO-24) : préparation `system`, archive de `/etc`, `/root`, `/usr/local`, `/opt` et `/var/spool/cron` avec propriétaires, droits, ACL, attributs et liens, toujours chiffrée par age, `system.json`, schéma 5 du webhook (lot 1) ; manifeste des droits de `/home` et `/srv` (lot 2) ; `restore --system` guidé (lot 3) ; modèle Linux et fiche de restauration dans la console kura-ctl (lot 4) | lots 1 à 3 **faits** |

Commandes disponibles : `run`, `validate`, `status`, `history`, `credentials`, `import`, `install`, `config`,
`uninstall`, `suspend`, `tray`, `self-update`, `restore`, `verify`, `certificate`, `vss`, `version`.

## Systèmes pris en charge

Windows (10, 11, Server) et Linux (Ubuntu 24.04, Debian 12 ; Fedora ensuite) ; macOS (13 Ventura ou plus
récent, Apple silicon et Intel) est en cours : chaque release en contient les archives
(`kura-agent_<version>_darwin_amd64.tar.gz` pour Intel, `darwin_arm64` pour Apple silicon), non
signées, pour essai (`xattr -d com.apple.quarantine kura-agent` après téléchargement). Le cœur de l'agent (configuration, garde-fou, synchronisation, bilan,
paquet `.kura`, état) est commun et testé partout ; les fonctions qui dépendent du système sont
séparées, un fichier par système, et recensées dans `internal/platform` :

| Fonction | Paquets | Windows | Linux, macOS |
| --- | --- | --- | --- |
| planification | `schedtask`, `systemd`, `launchd` | oui | Linux : oui (timer systemd) ; macOS : oui (démons launchd sous root, rattrapage au démarrage) |
| coffre des secrets | `creds` | oui | Linux : oui (systemd-creds) ; macOS : oui (AES-256-GCM, clé dans le trousseau Système) |
| installation | `setup`, `install` | oui | Linux : oui ; macOS : oui (root ; accès complet au disque à accorder à la main) |
| CLI AWS automatique | `awsinstall` | oui | Linux : oui (zip signé PGP) ; macOS : oui (`AWSCLIV2.pkg` signé par l'équipe Apple d'Amazon, notarisé) |
| icône et canal vers l'icône | `tray`, `ipc` | oui | non pris en charge |
| fermeture d'applications | `procs` (pré-tâches) | oui | non pris en charge |
| export SQL Server | `prepare` (`db_export`, `engine: sqlserver`) | oui | non pris en charge (PostgreSQL, MySQL : oui) |
| volumes Docker | `prepare` (`docker_volume`), `docker` | non pris en charge | Linux : oui (Docker Engine, root) ; macOS : non pris en charge |
| mode système | `prepare` (`system`), `sysrestore` | non pris en charge (EVO-27) | Linux : oui (Ubuntu 24.04, Debian 12) ; macOS : non pris en charge |
| test de restauration | `verify` | oui | oui ; le contrôle d'une sauvegarde SQL Server (`RESTORE VERIFYONLY`) suit l'export SQL Server, Windows seul |
| certificat de PRA | `certificate`, `pkg/pra` | oui | oui (clé dans le coffre de chaque système) |
| clichés VSS | `vss`, `runner` (section `vss`, `kura-agent vss test`) | oui | non pris en charge (clichés LVM, btrfs, ZFS : EVO-26) |
| blocage de la mise en veille | `power` (pendant `run`) | oui | non pris en charge |

Hors Windows, une commande qui a besoin d'une fonction absente s'arrête tout de suite et dit ce
qui manque. Sous Linux, toutes les commandes fonctionnent sauf `tray` (avec `sudo` pour le coffre
et l'installation) ; une configuration avec `pre_tasks`, `post_tasks` ou une section `vss` y est
refusée (fermeture d'applications et icône à venir ; clichés : EVO-26). Sous macOS (13 Ventura ou plus récent), toutes les commandes fonctionnent sauf `tray`, avec
`sudo` pour le coffre et l'installation ; mêmes refus de `pre_tasks` et `post_tasks`. Avant la
première sauvegarde, accorder l'accès complet au disque à `/usr/local/bin/kura-agent`
(Réglages Système > Confidentialité et sécurité) : sans lui, Documents, Bureau et Mail restent
illisibles, même pour root. Hors système pris en charge :

```text
$ kura-agent install
kura-agent install : non pris en charge sous freebsd dans cette version (manque : installation,
planification, coffre des secrets, installation de la CLI AWS).
```

### Installer sous Linux (Ubuntu 24.04, Debian 12)

Le paquet Debian de la release (`kura-agent_<version>_amd64.deb`, ou `arm64`) installe
l'exécutable dans `/usr/bin` et crée le compte de service ; il ne configure rien :

```bash
sudo apt install ./kura-agent_0.7.0_amd64.deb
sudo kura-agent install --package <fichier>.kura   # ou --config config.yaml
```

Le paquet dépend de `systemd` (250 ou plus récent), `gpgv` et `ca-certificates` ; exemple de configuration dans `/usr/share/doc/kura-agent/examples/config.yaml`.
`apt remove` retire aussi le timer et le service (`kura-agent uninstall`) ; `apt purge` efface en
plus configuration, état, journaux et secrets `kura.*` (le compte `kura-agent` reste). Construction :
`make deb` (ou `scripts/build-deb.sh VERSION ARCH BINAIRE DOSSIER`) ; la CI installe le paquet sur
un vrai Ubuntu, le met en place (compte, timer) puis le purge à chaque commit ; elle l'installe
aussi sous Debian 12 et y fait relire les unités générées par `systemd-analyze verify` (systemd 252).

`install` (rejouable, comme sous Windows) :

1. crée le compte de service `kura-agent` s'il manque (`systemd-sysusers`) ;
2. prépare `/var/lib/kura` et `/etc/kura`, et le coffre `/etc/credstore.encrypted` (root) ;
3. installe la CLI AWS si elle manque (zip signé, voir plus bas), dans un dossier de travail de
   root (`/var/cache/kura-install`) ;
4. range les secrets du paquet ;
5. garde l'exécutable s'il est déjà dans `/usr/bin` ou `/usr/local/bin`, sinon le copie dans
   `/usr/local/bin/kura-agent` ;
6. demande les secrets manquants, lance `validate` sur la nouvelle configuration et s'arrête là en
   cas d'échec (configuration en place inchangée) ;
7. installe la configuration dans `/etc/kura/config.yaml` (ancienne version gardée en `.bak`) ;
8. écrit `kura-sync.service` et `kura-sync.timer` (et, avec systemd 250 à 253, l'unité
   complémentaire des secrets, voir plus bas), puis active le timer.

`install` lit la version de systemd (`systemctl --version`) et refuse, avant toute modification,
un systemd plus ancien que 250.

Ensuite : `sudo systemctl start kura-sync.service` (une vraie exécution, comme planifiée),
`kura-agent status`, `systemctl list-timers kura-sync.timer`, `journalctl -u kura-sync.service`.
`tray.allow_run_now` est ignoré sous Linux pour l'instant.

`sudo kura-agent uninstall` retire le timer, le service et l'exécutable copié dans
`/usr/local/bin` ; `--purge` efface aussi les secrets `kura.*` du coffre, `/var/lib/kura`,
`/var/log/kura`, `/etc/kura` et `/var/cache/kura-install`. Le compte `kura-agent` est gardé.

Sous Linux, la planification est un timer systemd, `kura-sync.timer`, qui lance le service
`kura-sync.service` (`kura-agent run --scheduled`, déroulé aussi dans `journalctl -u kura-sync`). Les deux unités sont générées depuis
`schedule` avec la même règle que la tâche Windows, vérifiée en CI contre `systemd-analyze` :
`daily` et `weekly` à l'heure dite les jours choisis ; `hourly` toutes les heures à la minute dite,
par séries de 24 h qui démarrent à l'heure dite les jours choisis. `run_if_missed` devient
`Persistent=true`, `max_duration` + 15 min la limite de systemd. Le service tourne sous le compte
`kura-agent`, avec la seule capacité `CAP_DAC_READ_SEARCH` (lecture de tout le disque, transmise à
aws), en écriture dans `/var/lib/kura` et `/var/log/kura` seulement. `install` les mettra en place
quand l'installation Linux sera écrite.

Sous Linux, chaque secret est chiffré par `systemd-creds` (clé de la machine, et puce TPM si elle
existe) dans `/etc/credstore.encrypted/kura.<nom>`, réservé à root ; le nom est inscrit dans le
chiffré, un fichier renommé est refusé. Le service ne lit jamais ces fichiers : systemd les lui
déchiffre au démarrage (`ImportCredential=kura.*`) dans `$CREDENTIALS_DIRECTORY`, lisible par lui
seul.

`ImportCredential=` n'existe qu'à partir de systemd 254. De 250 à 253 (Debian 12 : systemd 252),
`install` écrit à la place l'unité complémentaire
`/etc/systemd/system/kura-sync.service.d/kura-credentials.conf`, une ligne par secret du coffre :

```ini
[Service]
LoadCredentialEncrypted=kura.wasabi:/etc/credstore.encrypted/kura.wasabi
LoadCredentialEncrypted=kura.vw-db:/etc/credstore.encrypted/kura.vw-db
```

Les secrets arrivent au même endroit (`$CREDENTIALS_DIRECTORY/kura.<nom>`) et le service reçoit,
comme avec `ImportCredential=kura.*`, tous les secrets `kura.*` du coffre. systemd refuse de
démarrer un service dont un secret déclaré manque : la liste suit donc le coffre, pas la
configuration, et chaque enregistrement ou suppression (`credentials set`, `set-aws`, `delete`,
`import`, `install`, `config apply`) la réécrit et recharge systemd. Après une mise à niveau vers
systemd 254 ou plus, le prochain `install` (ou `config apply` qui change la planification)
revient à `ImportCredential=` et retire l'unité complémentaire ; d'ici là, elle continue de
fonctionner. `uninstall` la retire avec le service. Les commandes lancées avec `sudo` (`credentials`, `import`, `validate`) les déchiffrent
elles-mêmes. Le compte de service `kura-agent` (système, sans mot de passe ni shell, dossier
`/var/lib/kura`) est créé par `systemd-sysusers` s'il manque.

Sous Linux, la CLI AWS absente s'installe depuis le zip officiel de l'architecture
(`awscli-exe-linux-x86_64.zip` ou `-aarch64.zip`) et sa signature `.sig`, fournis à côté du paquet
ou téléchargés chez AWS. La signature est vérifiée par `gpgv` avec la clé « AWS CLI Team »
intégrée à l'agent, dont l'empreinte est contrôlée (`FB5D B77F D5C1 18B8 0511 ADA8 A631 0ACC 4672
475C`, valable jusqu'au 1er juillet 2027 : une clé prolongée ou nouvelle demande une mise à jour de
kura-agent) ; puis `aws/install` installe dans `/usr/local/aws-cli`, lien `/usr/local/bin/aws`.
La CLI du paquet snap (`/snap/bin/aws`) est écartée : `snap-confine` exige des droits que le
service n'a pas (il ne garde que la lecture du disque), elle échoue sous le service alors qu'elle
marche avec `sudo`. `install` installe alors la version officielle, cherchée avant elle.

`KURA_DEV=1` autorise, pour le développement uniquement, des remplaçants non sûrs (secrets non
chiffrés, processus lus dans `/proc`) ; il est ignoré, avec un message, dans une commande
lancée en root (ou administrateur, SYSTEM). Emplacements prévus : `/var/lib/kura`, `/etc/kura` et
`/var/log/kura` sous Linux ; `/Library/Application Support/Kura` et `/Library/Logs/Kura` sous
macOS (`internal/paths`). Les exclusions (`--exclude`) suivent les règles du système : sans casse
ni sens des barres sous Windows, chemins Unix tels quels ailleurs.

## Compiler

Go 1.27 ou plus récent. Première fois, avec accès à Internet :

```sh
go mod tidy          # télécharge les dépendances et crée go.sum
```

Puis, depuis n'importe quel système :

```sh
make test            # ou : go test ./...
make windows         # produit dist/kura-agent.exe (Windows x64)
```

Sans `make` :

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.version=0.2.0 -X main.commit=$(git rev-parse --short HEAD)" \
  -o dist/kura-agent.exe ./cmd/kura-agent
```

## Intégration continue et publication

**CI** (`.github/workflows/ci.yml`), à chaque push sur `main` et à chaque pull request :

- Linux : `go.mod`/`go.sum` à jour, `gofmt`, `go vet` pour Linux et Windows, tests avec détection de
  concurrence, puis `kura-agent.exe` conservé 14 jours comme artefact du build ;
- Windows : tests sur un vrai Windows (verrou, chemins, remplacement de fichiers), vrais clichés VSS
  (`KURA_TEST_VSS=1` : fichier ouvert en exclusif relu dans le cliché, CLI AWS du runner vers un faux
  bucket local, `.ost` de `FilesNotToSnapshot` gardé, cliché disparu après l'exécution) et lancement
  du binaire ;
- Linux, en root : archive du système extraite par GNU tar et comparée à l'origine (`KURA_TEST_SYSTEM=1`,
  propriétaires, droits, ACL, capacités) ; machine sauvegardée dans un conteneur et remontée par
  `restore --system` dans un autre, neuf, où les comptes ont d'autres numéros (`sshd -t`, `visudo -c`,
  services démarrés ; `KURA_TEST_SYSTEM=save` puis `restore`) ; volumes Docker contre le Docker Engine du runner ;
- Debian 12 : unités générées relues par `systemd-analyze verify` avec systemd 252 (secrets déclarés
  un par un), paquet deb installé puis purgé.

**Publication** (`.github/workflows/release.yml`), déclenchée par un tag. Le plus simple :
Actions › *Nouvelle version* › *Run workflow* sur `main`, avec la version (ex. `0.21.0`). Ce
workflow refuse une version vide, d'une autre forme que `X.Y.Z`, `X.Y.Z-alpha.N`, `X.Y.Z-beta.N` ou
`X.Y.Z-rc.N`, ou pas plus grande que la dernière étiquette, attend la CI verte du dernier commit de
`main`, pose l'étiquette `v0.21.0` et lance la publication (contrôles : `scripts/check-version.py`).
À la main, c'est :

```sh
git tag v0.2.0
git push origin v0.2.0
```

Le workflow relance les tests, compile `kura-agent.exe` avec la version du tag, le signe si un
certificat est configuré, puis publie une release GitHub avec :

- `kura-agent_0.2.0_windows_amd64.zip` : l'exécutable, le README et `config.example.yaml` ;
- `kura-agent_0.2.0_windows_amd64.exe` : l'exécutable seul ;
- `SHA256SUMS` : les sommes de contrôle.

Un tag avec suffixe publie une **préversion** : `-alpha.N` pour le canal pre-release, `-beta.N` ou
`-rc.N` pour le canal beta (voir « Canal de mise à jour »). Elle porte le drapeau « pre-release » de
GitHub, n'est jamais « Latest » et ses notes disent en tête quel canal la reçoit. Une beta ne devient
pas stable en retirant ce drapeau : la stable est une nouvelle étiquette, donc un nouveau binaire.

**Correctif stable pendant une beta.** Publié depuis `main`, `0.30.1` embarquerait le code de la beta
`0.31.0-beta.1` : le workflow le refuse. Créer la branche `release/0.30` sur l'étiquette de la dernière
stable, y porter le correctif, attendre sa CI, puis lancer *Nouvelle version* sur cette branche :

```sh
git switch -c release/0.30 v0.30.0
git cherry-pick <correctif>
git push -u origin release/0.30
```

Sur `release/X.Y`, le workflow n'accepte qu'une stable de cette série, plus grande que la dernière
stable, et refuse une branche qui contient une étiquette plus élevée. Il s'exécute avec les fichiers de
la branche : la série doit partir d'une version qui connaît déjà ces branches. Reporter ensuite le
correctif sur `main`.

**Signature Authenticode** : pas de certificat pour l'instant, l'exécutable est publié non signé.
Chaque release l'indique alors en tête de ses notes, avec la marche à suivre face à SmartScreen
(*Informations complémentaires* → *Exécuter quand même*, ou `Unblock-File`) et la vérification de
l'empreinte avec `Get-FileHash` contre `SHA256SUMS`. Certains antivirus peuvent aussi signaler un
exécutable Go non signé : prévoir une exclusion pour `C:\Program Files\Kura\` si besoin.

Pour signer plus tard, ajouter dans *Settings → Secrets and variables → Actions* :

| Secret | Contenu |
| --- | --- |
| `WINDOWS_SIGNING_CERT` | certificat de signature de code `.pfx`, encodé en base64 |
| `WINDOWS_SIGNING_PASSWORD` | mot de passe du `.pfx` |

Pour encoder le certificat sous Windows :
`[Convert]::ToBase64String([IO.File]::ReadAllBytes("cert.pfx")) | Set-Clipboard`.

**Dependabot** (`.github/dependabot.yml`) propose chaque semaine les mises à jour des modules Go et
des actions GitHub.

## Installer sur un serveur (étape 4)

Prérequis : une invite de commandes **« Exécuter en tant qu'administrateur »**, le zip de la release
décompressé. La CLI AWS v2 est installée par `install` si elle manque (voir plus bas).

Le plus simple : préparer le poste dans la console [kura-ctl](https://github.com/E-C-G/kura-ctl), qui
remet un kit (exécutables, MSI de la CLI AWS, paquet `.kura` avec configuration et secrets) ; voir
[Installer depuis un paquet de la console](#installer-depuis-un-paquet-de-la-console). À la main :

1. Préparer la configuration à partir de `configs/example.yaml` : remplacer les valeurs fictives
   (`acme-srv01`, `alice`, région, chemins) et garder les secrets hors du fichier :
   ```yaml
   profile:
     aws_cli: "C:/Program Files/Amazon/AWSCLIV2/aws.exe"
     aws_credentials: credential:wasabi     # clés d'accès Wasabi, saisies pendant l'installation
   notify:
     report:
       type: healthchecks
       url: credential:hc-url               # URL de ping, saisie pendant l'installation
   ```
   `notice_seconds` est le préavis affiché par l'icône avant de fermer Outlook (120 s dans
   l'exemple) ; `0` reproduit un script `taskkill /F`.
2. Installer, depuis le dossier du zip (qui contient `kura-agent.exe` et `kura-agentw.exe`) :
   ```bat
   kura-agent.exe install --config C:\chemin\vers\config.yaml
   ```
   `install` est rejouable : relancé avec un nouvel exécutable ou une configuration modifiée, il met à
   jour l'installation (l'ancienne configuration est gardée en `config.yaml.<date>.bak`). Il :
   - protège `C:\ProgramData\Kura` (Utilisateurs en lecture seule, coffre réservé aux administrateurs,
     propriétaire : groupe Administrateurs). Un dossier créé à l'avance par un compte non
     administrateur (qui en resterait propriétaire et pourrait se rendre l'accès) ou une jonction
     à sa place sont refusés, avec la commande pour les supprimer ; même contrôle pour
     `credentials\` et `awscli\` ;
   - copie l'exécutable dans `C:\Program Files\Kura\` ;
   - demande les secrets référencés par `credential:` qui manquent au coffre (saisie masquée) ;
   - lance `validate` (configuration, aws.exe, accès au bucket, bilan) sur la nouvelle
     configuration et **s'arrête là** en cas d'échec, sans toucher ni à la configuration en place
     ni à la tâche ;
   - copie la configuration dans `C:\ProgramData\Kura\config.yaml` (les 20 dernières versions
     gardées en `config.yaml.<date>.bak`) ;
   - crée ou remplace la tâche **`\Kura\Sync`** : compte **SYSTEM** (aucun mot de passe ; il lit
     le profil des utilisateurs et arrête Outlook dans leur session), autorisations maximales,
     déclencheur tiré de `schedule`, rattrapage si `run_if_missed`, pas de seconde instance, arrêt
     par Windows à `max_duration` + 15 min (l'agent s'arrête lui-même à `max_duration`), lancement
     autorisé aux comptes de `tray.allow_run_now` ; action `run --quiet --scheduled` ;
   - supprime le compte `svc-kura` des versions 0.3.0 à 0.4.1 s'il existe ;
   - copie `kura-agentw.exe` (le même programme, sans console) et le lance à chaque ouverture de
     session (`HKLM\...\Run`) : l'icône ne reste ouverte que pour les comptes de `tray.users`. Dans
     une session déjà ouverte, la lancer à la main : `"C:\Program Files\Kura\kura-agentw.exe" tray`.
3. Vérifier :
   ```bat
   "C:\Program Files\Kura\kura-agent.exe" run --dry-run
   schtasks /Run /TN \Kura\Sync
   "C:\Program Files\Kura\kura-agent.exe" status
   ```
   La simulation ne ferme pas Outlook et ne modifie rien dans le bucket. `schtasks /Run` lance une
   vraie exécution sous SYSTEM, comme la nuit.

### CLI AWS absente

Si `aws` n'est pas dans `C:\Program Files\Amazon\AWSCLIV2` (et que
`profile.aws_cli` est vide ou désigne ce dossier), `install` installe la CLI AWS v2 juste après
avoir protégé `C:\ProgramData\Kura` :

1. MSI fourni : `--aws-cli FICHIER` (ancien nom : `--aws-cli-msi`), sinon `AWSCLIV2.msi` posé à
   côté du paquet `.kura` ou de `kura-agent.exe` ;
2. sinon, téléchargé depuis `https://awscli.amazonaws.com/AWSCLIV2.msi` (HTTPS, redirections
   HTTPS seulement) ;
   dans les deux cas, le MSI est d'abord copié dans `C:\ProgramData\Kura\awscli`, que seuls
   SYSTEM et les administrateurs peuvent modifier : un programme non élevé ne peut pas le
   remplacer entre la vérification de la signature et l'installation ;
3. **signature Authenticode vérifiée** (`Get-AuthenticodeSignature` du module système, profil et
   modules de l'utilisateur ignorés : chaîne de certificats, horodatage) : état `Valid` et organisation du signataire parmi `Amazon.com Services
   LLC`, `Amazon Web Services, Inc.`, `Amazon.com, Inc.` ; sinon rien n'est installé ;
4. `msiexec /i … /qn /norestart`, journal dans `C:\ProgramData\Kura\awscli\awscli-install.log`,
   puis `aws --version`.

Une CLI AWS v1 trouvée est refusée (la désinstaller, ou renseigner `profile.aws_cli`) ;
une CLI présente qui ne répond pas est signalée, et `validate` tranche. Une CLI v2 antérieure à
la version minimale (`MinCLIVersion`, 2.32.0) est mise à jour ; un paquet authentiquement signé
mais plus ancien, posé à côté du paquet `.kura`, est refusé (versions aux failles connues).

Un autre chemin dans `profile.aws_cli` n'est jamais installé automatiquement. L'agent cherche
d'abord `aws.exe` dans `C:\Program Files\Amazon\AWSCLIV2` (`/usr/local/bin/aws` sous Linux et
macOS), puis, sous Linux et macOS seulement, dans des dossiers fixes modifiables par root seul
(`/usr/local/bin`, `/usr/bin`, `/bin`) ; **jamais dans le PATH**, qu'un utilisateur pourrait
modifier pour substituer son propre `aws`. Une CLI installée ailleurs se désigne par
`profile.aws_cli`.

### Installer depuis un paquet de la console

La console prépare, pour un bucket, la configuration du poste et un **paquet d'installation**
`.kura` (configuration, clé du poste et autres secrets, chiffrés comme pour `import`), qu'elle remet
dans un kit zip avec `kura-agent.exe`, `kura-agentw.exe` et `AWSCLIV2.msi`. Sur le poste, kit
décompressé, depuis une console d'administration :

```bat
kura-agent.exe install --package acme-srv01.kura
```

`install` demande le mot de passe affiché par la console (trois essais), refuse un paquet expiré,
un paquet de clé seule (à passer par `import`) et une configuration dont le bucket ou
`profile.aws_credentials` ne correspond pas au paquet ; `--package` et `--config` s'excluent. Il installe ensuite la CLI AWS si besoin (le
MSI du kit est pris en premier), range les secrets du paquet dans le coffre (ils remplacent ceux de
même nom ; les anciennes valeurs sont remises si l'installation échoue ensuite), puis suit les
étapes ci-dessus. La configuration du paquet est installée telle qu'elle a été vérifiée, sans
passer par un fichier temporaire. Le paquet est supprimé une fois l'installation réussie
(`--keep` pour le garder). Une fois la première sauvegarde réussie, confirmer l'installation de la
clé dans la console.

### Migrer depuis un script planifié

Installer avec un horaire décalé de l'ancienne tâche, vérifier la simulation (les fichiers étant déjà
dans le bucket, peu d'envois et aucune suppression massive), laisser tourner une nuit les deux
mécanismes et comparer, puis désactiver et supprimer l'ancienne tâche et son script.

### Désinstaller

```bat
kura-agent uninstall              :: tâches \Kura\Sync et \Kura\Restore, icône, C:\Program Files\Kura
kura-agent uninstall --purge      :: efface aussi C:\ProgramData\Kura (configuration, secrets, journaux)
```

`uninstall` refuse de s'exécuter pendant une sauvegarde. Avant de retirer quoi que ce soit, il
signale la désinstallation en **alerte** à la destination du bilan (healthchecks `<url>/fail`,
webhook `protection_changed`, voir « Désactivation signalée ») ; une destination injoignable ne
l'empêche pas. Après une désinstallation voulue, mettre le check en pause chez healthchecks.

### Modifier la configuration installée

Depuis l'icône : **Modifier la configuration…** (voir l'icône, plus bas). En console
d'administration (Windows, `sudo` sous Linux et macOS) :

```bat
kura-agent config apply C:\chemin\vers\config.yaml           :: remplace la configuration installée
kura-agent config apply config.yaml --wait                     :: attend la fin d'une sauvegarde en cours
kura-agent config apply config.yaml --offline                  :: sans tester le bucket (refusé si profile change)
kura-agent config apply config.yaml --expect-sha256 EMPREINTE  :: refus si config.yaml a changé entre-temps
```

`config apply` fait comme `install` pour la seule configuration, sans copier d'exécutable ni
installer la CLI AWS :

1. refuse, avant toute écriture, une configuration invalide (chaque erreur avec sa ligne et sa
   colonne), un secret en clair (clé d'accès, URL de ping healthchecks : les mettre dans le coffre
   et écrire `credential:<nom>`) ou, avec `--expect-sha256`, une configuration installée qui a changé.
   L'empreinte attendue est celle du fichier ou celle de son texte aux fins de ligne près
   (`config.TextSHA256` : marque UTF-8 en tête, CRLF ou LF et retours à la ligne finaux ignorés),
   que donne la console kura-ctl pour une configuration copiée depuis le poste (*Afficher la
   configuration* de l'icône) puis importée dans la console ;
2. demande les secrets `credential:` absents du coffre ;
3. lance `validate` sur le nouveau texte, copié dans `C:\ProgramData\Kura\edit` (administrateurs
   seulement), sans le signal de test au bilan (la modification y est tracée une fois faite) ;
4. sous le verrou des exécutions (une sauvegarde en cours garde la configuration lue au départ ;
   sans `--wait`, refus), copie l'ancienne version en `config.yaml.<date>.bak` (20 gardées) et
   remplace `config.yaml` ;
5. réenregistre la planification seulement si `schedule`, `tray.users` ou `tray.allow_run_now`
   changent ; en cas d'échec, l'ancienne configuration et sa planification sont remises ;
6. inscrit la modification dans `logs\config-changes.log` (comptes, copie, lignes changées),
   garde la copie de référence `config.known.yaml` et signale la modification à la destination
   du bilan : **alerte** si elle affaiblit la protection, trace sinon (voir « Désactivation
   signalée »). `install` qui remplace une configuration différente fait de même.

Codes de sortie : 0 appliquée ou inchangée, 2 refusée ou en échec (configuration installée inchangée).

### Pourquoi SYSTEM

Jusqu'à la v0.4.1, la tâche tournait sous un compte dédié `svc-kura`, administrateur, sans mot de
passe stocké (mode S4U). Sur un poste Windows 11, Windows a refusé toute tâche S4U pour un autre compte
(« Accès refusé », même en autorisations limitées), alors qu'une tâche sous SYSTEM est acceptée.
`svc-kura` étant administrateur, il n'apportait pas de séparation réelle face à SYSTEM ; SYSTEM évite
en plus tout compte et tout mot de passe à gérer.

Une source sur un partage réseau (`\\serveur\partage`) serait lue avec le compte de la machine :
non prise en charge.

## L'icône (étape 5)

`kura-agentw.exe tray` tourne dans la session de chaque compte de `tray.users`. Elle ne copie rien et
n'a aucun droit particulier : si on la quitte, la sauvegarde planifiée continue seule.

| Icône | État | Info-bulle (exemple) |
| --- | --- | --- |
| nuage + coche verte | OK | Dernière sauvegarde réussie le 24/10 22:47 |
| nuage + flèche bleue (animée) | En cours | Sauvegarde en cours : Données serveur (1/2) |
| nuage + point d'exclamation orange | Avertissement | 24/10 22:47 : Outlook alice – 1 fichier(s) ignoré(s) |
| nuage + point d'exclamation orange | Espace disque faible (`notify.disk_free_warning`), après une erreur ou un retard | Espace disque faible : D: 3,2 Go libres |
| nuage + croix rouge | Erreur, garde-fou, configuration invalide | Échec le 24/10 22:47 : … |
| nuage gris + pause | Suspendu | Planification suspendue jusqu'au 27/10 08:00 |
| nuage + horloge orange | Retard | Aucune sauvegarde réussie depuis plus de 2 jours (`tray.late_after`, 48h par défaut) |

Menu (clic gauche ou droit) : dernière sauvegarde réussie, avec sa durée quand c'est la
dernière exécution (« 24/10 22:47, en 17 min »), et prochaine exécution ; **Sauvegarder
maintenant** (lance la tâche `\Kura\Sync`, comptes de `tray.allow_run_now`) ; **Annuler la
sauvegarde** pendant une exécution (mêmes comptes) ; **Suspendre** 1 h ou jusqu'à demain 08:00, puis
Reprendre (invite UAC : la suspension s'écrit dans `C:\ProgramData\Kura`) ; ouvrir les journaux ;
afficher la configuration (Bloc-notes, lecture seule) ; **Modifier la configuration…** (invite UAC,
voir ci-dessous) ; vérifier la configuration ; à propos ; quitter. **Restaurer mes fichiers…** pour
tous les comptes de `tray.users` (voir ci-dessous). **Détails de la dernière sauvegarde…** pour
les mêmes comptes (voir ci-dessous).

**Détails de la dernière sauvegarde.** Fenêtre en lecture seule, tirée de `status.json` (ni réseau,
ni droits d'administrateur) : résultat, début, fin, durée et ses phases ; tableau des jobs
(résultat, envoyés, supprimés, ignorés, tentatives, durée) et leurs messages ; préparations et leur
durée (temps de gel des conteneurs) ; fermeture d'Outlook et reports accordés ; espace libre par
volume, la ligne d'un volume sous le seuil en orange ; prochaine exécution ou suspension. Le bouton
*Copier* met ce texte dans le presse-papiers, pour l'envoyer au support. La rubrique machine n'y
figure pas : elle reste réservée au bilan. Sous Linux et macOS, `kura-agent status` affiche les
mêmes informations. Un second onglet, **30 derniers jours**, lit `history.jsonl` et donne le
résumé et le tableau des jobs de `kura-agent history` (voir « Historique des exécutions »),
calculés par le même paquet : exécutions prévues et manquées, résultats, réussite, plus long trou
sans sauvegarde réussie, durées ; *Copier* copie l'onglet affiché.

**Modifier la configuration.** L'entrée porte le bouclier UAC ; tous les comptes de `tray.users`
la voient, l'invite UAC décide (un compte standard saisit des identifiants d'administrateur).
L'icône lance `C:\Program Files\Kura\kura-agentw.exe config edit`, élevé et sans argument :
l'éditeur lit lui-même la configuration installée et n'a aucune boîte de fichier.

- texte YAML avec numéros de ligne et coloration ; Entrée reprend l'indentation, Tab insère deux
  espaces ; Ctrl+F / F3 : rechercher ; Ctrl+S : appliquer ;
- vérification continue (lecture, champs, comptes et dossiers du poste, secrets en clair) : la
  première erreur s'affiche avec sa ligne, un clic y mène ;
- **Appliquer…** montre les lignes ajoutées et retirées et ce qui sera refait, puis applique comme
  `config apply` : rapport de `validate` en bas de la fenêtre, secrets manquants saisis dans une
  boîte masquée, attente proposée si une sauvegarde est en cours, application sans tester le bucket
  proposée si seuls le bucket ou le bilan sont injoignables (et que `profile` ne change pas) ;
- si la configuration installée a changé pendant l'édition (`install`, `import`, autre édition),
  les deux versions sont montrées : remplacer par la sienne, recharger l'installée, ou revenir ;
- **Versions précédentes…** ouvre une copie `.bak` dans l'éditeur, à appliquer comme une modification ;
- **Exclure un fichier en échec…** liste les fichiers en échec ou ignorés (verrouillés, illisibles)
  à la dernière sauvegarde (`failed_files` de `status.json`, 50 par job au plus) ; le fichier
  choisi est ajouté en une ligne à l'`exclude` de son job (chemin relatif à la source, qui
  n'écarte que lui), à appliquer ensuite ; Ctrl+Z le retire. Si la liste est ancrée
  (`&dev_exclude`) et reprise par d'autres jobs (`*dev_exclude`), l'éditeur les nomme d'abord ;
- **Simuler…** lance `aws s3 sync --dryrun` sur le job choisi avec le texte en cours : envois et
  suppressions prévus, sans rien copier ni supprimer, sans toucher à l'état affiché par l'icône
  (impossible pour un job qui envoie une préparation). Comme pour une sauvegarde, une source qui
  est un lien est refusée et les liens ou jonctions de la source sont exclus ;
- avant d'appliquer, une liste ancrée modifiée et reprise par plusieurs jobs est signalée ;
- un seul éditeur à la fois ; la fermeture de la session n'écrit rien.

Une fois appliquée, l'icône de la session affiche une notification et relit la configuration.

**Restaurer mes fichiers.** Chaque compte de l'icône restaure ses propres fichiers, sans droits
d'administrateur, dans une fenêtre :

- un dossier (raccourcis : les dossiers sauvegardés où le compte peut écrire, dont son profil ;
  ou *Parcourir…*), une date (calendrier borné aux 90 derniers jours ; aujourd'hui = dernière
  sauvegarde), *Afficher* ;
- la liste des fichiers du dossier à cette date (sous-dossiers compris) : nom, taille, date de la
  sauvegarde, « supprimé le… », « modifié depuis » ; cases à cocher, *Tout cocher*, *Tout
  décocher* ; l'historique du fichier sélectionné en dessous ;
- *Restaurer* : dans un nouveau dossier « Restauration Kura AAAA-MM-JJ HHhMM » créé à côté du
  dossier choisi, ou à leur place pour les seuls fichiers supprimés ; jamais d'écrasement ;
- avancement dans la fenêtre, notification à la fin (un clic ouvre le dossier), bouton *Ouvrir le
  dossier*.

L'icône ouvre pour cela un second canal (`\\.\pipe\KuraRestore-<session>-…`, publié dans
`HKCU\Software\Kura\RestorePipe` le temps de la fenêtre) et lance la tâche `\Kura\Restore`
(SYSTEM, créée par `install`, lançable par les comptes de `tray.users`, une instance pour toutes les
sessions). La tâche (`kura-agent restore --serve`) joint la fenêtre (exécutable et session vérifiés
comme pour `run`) ; la fenêtre n'accepte qu'un client SYSTEM. Tout est vérifié par la tâche, avec le
jeton du processus de l'icône (pris lors de sa vérification) : le compte doit figurer dans
`tray.users` ; un fichier n'est listé que si le compte peut lister **son** dossier et y écrire
(contrôle d'accès de Windows fait avec son jeton, dossier par dossier : le sous-dossier privé d'un
dossier commun n'apparaît pas, ni le profil d'un autre compte), et, s'il est encore présent, le lire ;
un dossier disparu n'est restaurable depuis l'icône que dans le profil du compte (ailleurs, il a pu
appartenir à un autre compte : restauration par l'administrateur, en ligne de commande) ; hors du
profil, seuls les fichiers encore présents sont proposés (versions antérieures) : un fichier
supprimé d'un dossier commun a pu appartenir à un autre compte et rien sur le disque ne le prouve,
il se restaure par l'administrateur ; seuls les dossiers des disques du poste sont proposés (pas de
partage réseau) ; les fichiers sont écrits **en son nom** (emprunt
d'identité), donc à lui et seulement là où il pourrait écrire lui-même, et jamais à la place d'un
fichier existant, même apparu pendant la restauration. Jamais servis depuis l'icône, quoi que
contienne le bucket : les préfixes en quarantaine, tout chemin sous un dossier de l'agent
(données, coffre, configuration, journaux, programme), et les fichiers du coffre et paquets de
la console (`*.secret`, `*.kura`) où qu'ils se trouvent. Le compte ne voit jamais la clé. La date est
bornée à 90 jours par la tâche elle-même. Pas de verrou de la sauvegarde depuis l'icône (rien n'y
est remplacé ; un compte standard ne doit pas pouvoir bloquer la sauvegarde). Le dossier
« Restauration Kura … » se trouve dans une source sauvegardée : il partira à la sauvegarde
suivante, le supprimer une fois les fichiers remis en place. Journal et bilan comme en ligne de
commande, avec le compte qui a restauré ; journal de la tâche : `restore-tray.log` dans le dossier
des journaux. La tâche s'arrête 90 s après la fermeture de la dernière fenêtre, ou au bout de 30 min
sans demande.

Mise à jour, pour les seuls membres du groupe Administrateurs du poste (groupes imbriqués
compris ; sous UAC, le compte compte même si ses droits ne sont pas encore élevés) : **Mettre à
jour vers X…** (suivi de « (canal beta) » hors du canal stable) quand la recherche planifiée a noté
une version plus récente (grisé pendant une
sauvegarde), sinon **Rechercher une mise à jour** (`self-update --check`, sans élévation). Après
confirmation, l'icône lance `kura-agentw.exe self-update --yes --from-tray` avec élévation
(invite UAC) ; ce processus annonce l'avancement à toutes les icônes ouvertes (infobulle), la fin
(notification en cas d'échec) et, après une mise à jour réussie, leur demande de se relancer
depuis la nouvelle version, qui le notifie. Une icône n'accepte cette relance que d'un processus
élevé ou de SYSTEM. Un compte standard ne voit rien de la mise à jour.

Notifications : fin en erreur, garde-fou ou avertissement selon `notify.toast_on` (un clic ouvre le
journal de l'exécution), retard au démarrage puis une fois par jour.

**Préavis Outlook.** Quand une exécution doit fermer Outlook, `run` demande à l'icône de la session
où il tourne d'afficher une fenêtre au premier plan avec un compte à rebours de `notice_seconds` et
deux boutons, *Fermer maintenant* et *Reporter de 1 h* (`allow_postpone`, au plus `max` fois).
À l'échéance ou sur *Fermer maintenant*, l'icône ferme Outlook proprement (comme un clic sur la croix)
et attend `graceful_timeout` ; ce qui reste ouvert est alors arrêté de force (`force: true`). L'icône
relance Outlook dans la session (post-tâche `start_process`) dès que plus rien n'a besoin qu'il
reste fermé : jobs marqués `depends_on_pre_task` terminés, et source des préparations qui en
dépendent copiée (l'archive et son envoi se font ensuite, Outlook rouvert) ; au plus tard à la fin
de l'exécution, même si la sauvegarde a été annulée. Sans icône dans la session, ou sans réponse, `run` garde le comportement d'avant :
attente du préavis puis arrêt forcé, sans relance.

Sécurité : `run` et l'icône dialoguent par le canal `\\.\pipe\Kura-<n° de session>`, ouvert par
l'icône et accessible à son seul utilisateur, à SYSTEM et aux Administrateurs. `run` vérifie que le
canal est servi depuis la bonne session par `kura-agentw.exe` de son propre dossier, et s'y connecte
sans que l'icône puisse emprunter son identité. Une annulation n'est acceptée que d'une session dont
le compte figure dans `tray.allow_run_now`.

**Suspension** (aussi en ligne de commande, console d'administration) :
```bat
kura-agent suspend 4h          :: ou tomorrow (demain 08:00), 31 jours au plus
kura-agent suspend off         :: reprise
kura-agent suspend --force 4h  :: même sans destination du bilan connue (non signalée)
```
Pendant une suspension, la tâche (`run --scheduled`) se termine aussitôt sans rien faire ; un
`kura-agent run` lancé à la main n'est pas concerné. La suspension est signalée tout de suite à la
destination du bilan : en **alerte** si au moins une exécution planifiée tombe dedans, en trace
sinon ; la reprise est une trace (voir « Désactivation signalée »).

Pendant les essais : `run` ne dialogue qu'avec les icônes lancées depuis **son propre dossier**.
Lancé depuis le dossier du zip, il ne joint pas les icônes installées dans `C:\Program Files\Kura`
(préavis par simple attente, pas de relance d'Outlook) et le signale au démarrage. Pour essayer le
préavis, lancer `"C:\Program Files\Kura\kura-agent.exe" run` ou `schtasks /Run /TN \Kura\Sync`.

Les préavis s'affichent un par un ; celui d'une exécution arrêtée en cours de route se ferme dès
que la connexion avec elle est perdue.

Journal de l'icône : `%LOCALAPPDATA%\Kura\tray.log`.

## Bilan de chaque exécution (étape 3)

Chaque exécution réelle peut envoyer son bilan à **une** destination, réglée dans `notify.report`.
Une simulation (`--dry-run`) n'envoie jamais rien. Une destination injoignable ne fait jamais
échouer la sauvegarde : l'erreur est journalisée dans `run.log`.

### healthchecks.io (ou instance auto-hébergée)

```yaml
notify:
  report:
    type: healthchecks
    url: https://hc-ping.com/<uuid-du-check>
```

| Moment | Appel |
| --- | --- |
| Début de l'exécution | `<url>/start?rid=…` (mesure de la durée, détection d'un blocage) |
| Fin, tous les jobs réussis (OK ou fichiers ignorés) | `<url>?rid=…` |
| Fin en erreur, garde-fou, job sauté, annulation | `<url>/fail?rid=…` |

- Le même `rid` relie le début et la fin. Le corps de la fin, visible dans le journal du check
  (10 ko au plus), commence par trois lignes de tête puis donne le résumé :

  ```text
  kura-agent 0.24.0 sur SRV01 (Windows Server 2022 Standard, build 20348.2849, CLI AWS 2.27.3)
  Durée 17 min 13 s (pré-tâches 12 s, préparations 4 min, jobs 13 min) ; prochaine exécution dim. 25/10 22:30
  Espace libre : C: 38 Go (16 %) ; D: 3,2 Go (0 %) ← attention
  kura-agent 2026-10-24_2230 : ok (code 0)
  pré-tâche outlook.exe : ok, 2 trouvé(s), 2 arrêté(s), 2 fermé(s) depuis l'icône, 1 report accordé
  préparation compta-db (db_export) : ok, 0 fichier(s), 52428800 octet(s), 41 s
  job data : ok, 214 envoi(s), 3 suppression(s), 1 tentative, 10 min 12 s
  ```

  Trop long, le texte perd d'abord le détail des préparations, puis celui des pré-tâches, puis les
  messages des jobs ; jamais les lignes de tête ni le résultat d'un job.
- healthchecks alerte aussi quand **aucun** signal n'arrive à l'heure prévue : serveur éteint,
  tâche désactivée. Régler la période et le délai de grâce du check sur la planification.
- Une exécution partielle (`--job`) ne touche pas au check : ni début, ni fin.
- Un espace libre faible ne fait jamais passer le check en échec : il apparaît sur la troisième
  ligne (`← attention`), et seulement là.
- `kura-agent validate` envoie un signal `<url>/log`, qui s'inscrit au journal du check sans changer
  son état.

### Seuil d'espace libre

```yaml
notify:
  disk_free_warning:
    percent: 10        # 0 : pas de seuil en pourcentage
    min: 5GB           # 0 : pas de seuil en volume
```

Le bilan avertit quand un volume utilisé (zone de préparation, sources des jobs) passe sous
**les deux** seuils, autrement dit sous le plus petit des deux : sur un disque de 1 To, sous
5 Go libres ; sur un disque de 30 Go, sous 3 Go. Sans ce bloc : 10 % et 5 GB. Les deux valeurs
sont facultatives ; unités `MB`, `GB`, `TB` (puissances de 1024, comme l'Explorateur) ; une
valeur sans unité autre que `0` est refusée par `validate`. L'avertissement ne change ni le
résultat, ni le code de sortie, ni l'état du check.

### Webhook générique (Make, n8n…)

```yaml
notify:
  report:
    type: webhook
    url: https://hook.example.com/kura
    token: credential:webhook   # facultatif
    hmac: true                  # facultatif, demande un token
```

L'agent envoie en `POST` un bilan JSON à la fin de chaque exécution réelle :

```json
{
  "event": "run_finished",
  "schema": 5,
  "host": "SRV01",
  "profile": "acme-srv01",
  "bucket": "acme-srv01",
  "run_id": "2026-10-24_2230",
  "result": "ok",
  "success": true,
  "exit_code": 0,
  "partial": false,
  "started_at": "2026-10-24T22:30:02+02:00",
  "ended_at": "2026-10-24T22:47:15+02:00",
  "last_success": "2026-10-24T22:47:15+02:00",
  "agent_version": "0.24.0",
  "sent_at": "2026-10-24T20:47:16Z",
  "prepares": [
    { "id": "compta-db", "type": "db_export", "result": "ok", "size": 52428800, "duration_s": 41.2,
      "databases": ["compta"] },
    { "id": "volumes", "type": "docker_volume", "result": "ok", "files": 2, "size": 7340032, "duration_s": 198.6,
      "pause_s": 12.4, "paused": ["app-db-1"], "volumes": [{ "name": "app_pgdata", "size": 7340032, "entries": 1532 }] },
    { "id": "systeme-chiffre", "type": "age", "result": "ok", "files": 3, "size": 48234496, "duration_s": 21.7,
      "system": { "entries": 3412, "size": 157286400, "changed": 0, "accounts": 9, "mounts": 0, "manifest": 48210, "unreadable": 0 } }
  ],
  "jobs": [
    { "id": "data", "result": "ok", "uploaded": 214, "deleted": 3, "exit_code": 0,
      "attempts": 1, "duration_s": 612.3, "guard_s": 38.1, "snapshot": "vss" },
    { "id": "outlook", "result": "warning", "uploaded": 2, "deleted": 0, "skipped": 1, "locked": 1, "exit_code": 2,
      "message": "cliché impossible : espace des clichés insuffisant (0x8004231F) ; lecture directe ; 1 fichier(s) ignoré(s), souvent verrouillés ; voir outlook.log",
      "attempts": 3, "duration_s": 165.9, "snapshot": "live", "snapshot_error": "espace des clichés insuffisant (0x8004231F)" },
    { "id": "pst", "result": "not_due", "uploaded": 0, "deleted": 0, "exit_code": 0,
      "message": "pas dû : dernière réussite le 17/10/2026, prochain passage possible le 24/10/2026",
      "attempts": 0, "duration_s": 0, "next_due": "2026-10-24T00:00:00+02:00" }
  ],
  "duration_s": 1033.4,
  "phases": { "pre_tasks_s": 12.1, "prepare_s": 239.8, "jobs_s": 778.2, "post_tasks_s": 3.2, "snapshot_s": 4.1 },
  "next_run": "2026-10-25T22:30:00+02:00",
  "suspended_until": "2026-10-25T08:00:00+02:00",
  "pre_tasks": [
    { "process": "outlook.exe", "result": "ok", "found": 2, "closed": 2, "graceful": 2, "postponed": 1 }
  ],
  "machine": {
    "os": "windows", "os_name": "Windows Server 2022 Standard", "os_build": "20348.2849",
    "arch": "amd64", "boot_time": "2026-10-12T07:41:00+02:00",
    "aws_cli_version": "2.27.3", "time_zone": "Europe/Paris"
  },
  "disks": [
    { "path": "C:\\", "free_bytes": 41234567168, "total_bytes": 254721126400, "used_by": ["staging", "data"] },
    { "path": "D:\\", "free_bytes": 3435973836, "total_bytes": 1000202273280, "used_by": ["outlook"], "low": true }
  ],
  "warnings": ["D: 3,2 Go libres sur 932 Go (0 %)"]
}
```

- `success` est vrai quand tous les jobs configurés ont tourné sans erreur (ou n'étaient pas dus
  et restent à jour) ; `partial` quand l'exécution a été lancée avec `--job`.
- `locked` (seulement s'il y en a) : fichiers verrouillés tolérés (`locked_files`) pas encore
  sauvegardés.
- `prepares` (seulement si des préparations ont tourné) : `id`, `type`, `result`, `files`, `size`
  (octets), `message` ; depuis le schéma 2, `duration_s`, `databases` (`db_export`), et pour
  `docker_volume` `pause_s` (temps de gel des conteneurs), `paused` (conteneurs gelés), `volumes`
  (`name`, `size`, `entries`) ; depuis le schéma 4, `snapshot` et `snapshot_error` (`zip`, `gpg`
  et `age` avec `source` lus dans un cliché VSS) ; depuis le schéma 5, `system` (voir plus bas).
- **Schéma 2** (agent 0.24 et suivants) : `schema` vaut 2 ; un bilan sans `schema` est de la
  version 1. Aucun champ de la version 1 n'est renommé, retiré ni changé de type : un scénario
  Make ou n8n existant continue de fonctionner. Champs ajoutés :
  - `duration_s` : durée totale ; `phases` : `pre_tasks_s` (fermeture d'Outlook, reports
    compris), `prepare_s` et `jobs_s` (sommes des préparations et des jobs), `post_tasks_s`
    (relance d'Outlook). Les pré-tâches avancent en même temps que les jobs qui n'en dépendent
    pas : la somme des phases peut dépasser la durée totale. Durées en secondes, celles de
    `status.json`.
  - par job : `attempts` (tentatives de synchronisation), `duration_s`, `guard_s` (parcours de
    la source et simulation du garde-fou, toutes tentatives comprises).
  - `pre_tasks` (seulement s'il y en a eu) : `process`, `result`, `found`, `closed`,
    `graceful` (fermetures douces par l'icône), `postponed` (reports accordés), `message`.
  - `next_run` : prochain déclenchement planifié, à l'heure de la machine ; `suspended_until`
    pendant une suspension (`kura-agent suspend`), `next_run` étant alors le premier
    déclenchement après elle.
  - `machine` : `os` (`windows`, `linux`, `darwin`), `os_name` (« Windows 11 Pro 24H2 »,
    « Debian 12 », « macOS 15.2 »), `os_build`, `kernel` (Linux et macOS), `arch`, `boot_time`,
    `aws_cli_version`, `time_zone`. Lus dans le registre `CurrentVersion` (Windows),
    `/etc/os-release`, `uname` et `/proc/stat` (Linux), `/usr/bin/sw_vers` (macOS), et
    `aws --version`. Une valeur illisible est omise, jamais devinée, et ne fait jamais échouer
    l'exécution.
  - `disks` : un par volume distinct, la zone de préparation d'abord : `path` (lettre de lecteur
    ou point de montage), `free_bytes`, `total_bytes`, `used_by` (`staging` et identifiants
    des jobs dont la source est sur ce volume), `low` quand il passe sous le seuil de
    `notify.disk_free_warning`.
  - `warnings` : avertissements qui ne changent ni `result`, ni le code de sortie, ni l'état du
    check healthchecks, comme « D: 3,2 Go libres sur 932 Go (0 %) ».
- **Schéma 3** (agent 0.27 et suivants) : `schema` vaut 3 ; ajoute la valeur `not_due` de
  `jobs[].result` (job à fréquence propre pas dû ce soir, voir
  [Fréquence et filtre par job](#fréquence-et-filtre-par-job)) et `jobs[].next_due`. Un
  scénario qui alerte sur tout job dont le `result` n'est pas `ok` doit ignorer `not_due` ;
  `success` et le `result` global n'en tiennent pas compte.
- **Schéma 4** (agent 0.29 et suivants) : `schema` vaut 4 ; ajoute, quand la section `vss` est
  activée (voir [Clichés VSS](#clichés-vss-windows)), `jobs[].snapshot` (`vss` : source lue
  dans un cliché ; `live` : lue en direct, par `vss: false`, volume sans clichés ou cliché
  impossible), `jobs[].snapshot_error` (pourquoi le cliché a été impossible) et
  `phases.snapshot_s` (création et libération des clichés), et les mêmes `snapshot` et
  `snapshot_error` pour les préparations qui lisent un dossier du poste (`prepares[]`). Sans
  section `vss`, ces champs sont absents.
- **Schéma 5** (agent 0.32 et suivants) : `schema` vaut 5 ; ajoute `prepares[].system` pour une
  [archive du système](#mode-système-system-linux) : `entries` (fichiers, dossiers et liens), `size`
  (octets lus, avant compression), `changed` (fichiers modifiés ou disparus pendant la lecture),
  `accounts` (comptes propriétaires distincts), `mounts` (points de montage non traversés),
  `manifest` (entrées du manifeste des droits), `unreadable` (celles dont les droits sont illisibles). Des
  nombres seulement, jamais un chemin ni un nom de compte. Absent sans préparation `system`.
- **Confidentialité.** Le bilan part chez un tiers et se limite au suivi : nom de la machine,
  système et version, architecture, date de démarrage, lettres de lecteur ou points de montage,
  espace libre, durées, noms des jobs et des processus fermés. Jamais d'adresse IP ou MAC, de
  nom de compte, de chemin sous les sources, de numéro de série ou d'identifiant matériel, de clé
  de produit ni de liste des logiciels. `include_machine: false` sous `notify.report` retire
  `machine` et `disks` (et leurs lignes du texte healthchecks) ; l'avertissement d'espace libre
  reste.
- Les bilans gardés dans `pending\` (voir plus bas) repartent tels qu'ils ont été écrits, seul
  `sent_at` change : un bilan de version 1 resté en attente pendant la mise à jour reste de
  version 1.
- Avec `token` seul, l'en-tête `X-Kura-Token` porte le jeton. Avec `hmac: true`, le jeton ne
  voyage plus : `X-Kura-Timestamp` et `X-Kura-Signature: sha256=<hex>`, HMAC-SHA256 de
  `<timestamp>.<corps>` avec le jeton, permettent au broker de vérifier l'origine du bilan et de
  refuser un bilan rejoué. Jeton, URL et noms de fichiers ne figurent jamais dans le corps.
- Aucune redirection n'est suivie (le jeton et l'URL de ping ne partent jamais ailleurs) ;
  l'adresse lue dans le coffre doit être en `https://`, comme dans la configuration.
- Adresses internes refusées : après résolution du nom, le bilan (et tout signal) ne part pas
  vers une adresse de bouclage, privée (10/8, 172.16/12, 192.168/16, fc00::/7), de lien local
  (169.254/16, fe80::/10) ou partagée (100.64/10), sans nouvelle tentative. Pour un webhook ou un
  healthchecks auto-hébergé sur le réseau local, voulu, poser `allow_private: true` sous
  `notify.report`. Derrière un mandataire (`HTTPS_PROXY`), c'est lui qui joint la destination.
- 3 essais (puis 5 s, puis 15 s d'attente) ; en cas d'échec, le bilan est gardé dans
  `C:\ProgramData\Kura\pending\` et renvoyé, dans l'ordre, avant le suivant (20 au plus).
- Côté broker, prévoir aussi un contrôle quotidien « aucun bilan réussi depuis 48 h », que l'agent
  ne peut pas faire lui-même quand le serveur est éteint.

Après chaque restauration (`kura-agent restore … --to`), le webhook reçoit un message à part,
sans effet sur le suivi des sauvegardes ; healthchecks reçoit le même résumé sur `<url>/log`
(journal du check, ni succès ni échec). Le message porte les chemins demandés, pas la liste des
fichiers ; il n'est pas mis en attente s'il ne passe pas.

```json
{
  "event": "restore_finished",
  "type": "restore",
  "host": "SRV01",
  "profile": "acme-srv01",
  "bucket": "acme-srv01",
  "agent_version": "0.13.0",
  "sent_at": "2026-10-28T10:12:41Z",
  "account": "SRV01\\admin",
  "mode": "to",
  "paths": ["D:\\Projets\\Clients"],
  "to": "E:\\Restauration",
  "at": "2026-10-20T23:59:59+02:00",
  "files": 37,
  "replaced": 0,
  "bytes": 441344,
  "skipped": 0,
  "ignored": 0,
  "failed": 0,
  "result": "ok",
  "exit_code": 0,
  "log": "C:\\ProgramData\\Kura\\logs\\restore-20261028-111203.log",
  "started_at": "2026-10-28T11:12:03+01:00",
  "ended_at": "2026-10-28T11:12:40+01:00"
}
```

`mode` : `to` (dossier à part), `in_place` ou `replace` (`to` vaut alors `en place`) ;
`result` : `ok`, `partial` (des fichiers en échec) ou `interrupted` ; `at` est absent pour
l'état de la dernière sauvegarde.

`restore --system` ajoute `system` (absent sinon) : `archived_at` (date de l'archive), `entries`, `created`,
`replaced`, `rights` (droits seuls remis), `same`, `kept` (laissés : identité, comptes), `accounts` (comptes et groupes
absents de la machine), `stripped` (bits setuid ou setgid retirés), `manifest`, `manifest_applied`,
`manifest_missing`. Des nombres et une date, jamais un nom tiré de l'archive.

### Désactivation signalée (EVO-31)

Un attaquant commence souvent par couper les sauvegardes. Sans signal, on ne le verrait qu'à
l'absence de ping, au bout de la période et du délai de grâce du check (26 h pour une sauvegarde
quotidienne). L'agent signale donc tout de suite, à `notify.report`, ce qui coupe ou modifie la
sauvegarde, à deux niveaux :

- **alerte** : healthchecks reçoit `<url>/fail` (le check passe en échec et prévient ; il repasse
  au vert à la prochaine sauvegarde réussie) ;
- **trace** : healthchecks reçoit `<url>/log` (journal du check, état inchangé).

| Événement | Quand | Niveau |
| --- | --- | --- |
| Suspension | `kura-agent suspend`, **Suspendre** de l'icône | alerte si au moins une exécution planifiée tombe dans la suspension, trace sinon |
| Passage planifié pendant une suspension | chaque `run --scheduled` sauté | alerte, à chaque passage |
| Suspension posée hors de Kura | `run --scheduled` devant un `suspend.json` que `kura-agent suspend` n'a pas écrit | alerte ; la suspension est ignorée et la sauvegarde a lieu |
| Reprise | `kura-agent suspend off`, pendant une suspension | trace |
| Désinstallation | `kura-agent uninstall`, avant tout retrait | alerte |
| Configuration modifiée | `config apply`, éditeur de l'icône, `install` sur une configuration différente | alerte si elle affaiblit la protection, trace sinon |
| Configuration modifiée hors de Kura | début de l'exécution suivante | alerte si elle affaiblit la protection, trace sinon |

Une modification **affaiblit la protection** quand elle retire ou change la destination du bilan,
retire un job ou change sa source, ajoute des exclusions à un job, pose `delete: true`, relâche le
garde-fou (`min_source_files` abaissé, `max_deletes` ou `max_delete_ratio` relevé ou mis à 0),
espace la planification (moins de déclenchements sur 14 jours), restreint un job (`include` posé
ou motif retiré, `every` allongé, jours `days` retirés), retire une préparation ou le test
de restauration (`verify` retiré ou `every: off`). Elle l'affaiblit aussi quand elle étend ce
que l'agent lance sur le poste : préparation ajoutée ou changée de type, gel des conteneurs
d'un `docker_volume` (le service rejoint alors le groupe `docker`), `pre_tasks` ou `post_tasks`
changées, outil de `tools` ajouté ou changé. Si elle retire ou change `notify.report`,
l'alerte part sur l'**ancienne** destination, celle que l'on surveille ; la nouvelle reçoit une trace.

**Suspension toujours signalée.** `kura-agent suspend` prend la destination du bilan dans la
configuration installée ou, si elle est illisible, dans sa copie de référence `config.known.yaml`.
Sans aucune destination connue, la suspension est refusée (code 2), sauf avec `--force`. Si
l'envoi échoue, la commande le dit, et le signal repart de toute façon à chaque passage planifié :
tant que dure la suspension, chaque `run --scheduled` envoie une alerte « passage planifié sauté »,
et le check reste en échec. Chaque suspension est notée dans `suspensions.jsonl` ; un
`suspend.json` qui ne correspond pas à la dernière entrée n'a pas été posé par la commande : il
est ignoré et signalé.

Corps du signal healthchecks :

```text
kura-agent : configuration modifiée depuis l'icône par SRV01\admin (+2 −5 lignes ; copie config.yaml.20261220-101203.bak)
protection affaiblie : job compta retiré ; exclusions ajoutées au job data (*.pst)
```

**Modification hors de Kura.** `install` et `config apply` gardent une copie de la configuration
installée, `config.known.yaml`, dans le dossier de données (aucun secret : seulement des références
`credential:`). Au début d'une exécution réelle de la configuration installée, l'agent compare
`config.yaml` à cette copie : s'ils diffèrent, il signale la modification (avec sa date et les
lignes changées), met la copie à jour, puis reprend la ligne dans les avertissements (`warnings`)
du bilan. Une même modification n'est signalée qu'une fois. Sans copie (poste mis à jour depuis une
version qui n'en gardait pas), elle est créée sans signal.

Le webhook reçoit un message `protection_changed`, signé comme `run_finished` (jeton ou HMAC),
sans file d'attente :

```json
{
  "event": "protection_changed",
  "schema": 1,
  "host": "SRV01",
  "profile": "acme-srv01",
  "bucket": "acme-srv01",
  "change": "config_changed",
  "alert": true,
  "by": "SRV01\\admin",
  "at": "2026-12-20T10:12:03+01:00",
  "reasons": ["job compta retiré", "exclusions ajoutées au job data (*.pst)"],
  "summary": "configuration modifiée depuis l'icône par SRV01\\admin (+2 −5 lignes ; copie config.yaml.20261220-101203.bak)",
  "agent_version": "0.27.0",
  "sent_at": "2026-12-20T09:12:04Z"
}
```

- `change` : `suspended`, `resumed`, `uninstalled`, `config_changed`, `config_changed_outside`.
- `until` (date de fin) et `skipped_runs` (exécutions planifiées sautées) : suspension seulement.
- `by` : compte qui a agi ; absent pour une modification hors de Kura (inconnu).
- `reasons` : affaiblissements trouvés, liste vide sinon.

Limites :

- Un signal qui ne part pas (destination injoignable) est affiché par la commande, sans bloquer la
  suspension, la désinstallation ni la modification.
- Une **tâche planifiée désactivée ou supprimée hors de Kura** (`schtasks /change /disable`,
  `systemctl disable kura-sync.timer`, `launchctl bootout`) n'est pas repérée : l'agent ne tourne
  plus. Seule l'absence de ping alerte : garder un délai de grâce court sur le check.
- Un administrateur qui coupe le réseau avant d'agir, ou modifie aussi `config.known.yaml`, n'est
  pas signalé : le repérage vise l'action visible et l'erreur de manipulation.

### Historique des exécutions : `kura-agent history`

`kura-agent status` ne montre que la dernière exécution ; `kura-agent history` résume les
dernières semaines, sur le poste même, à partir de `history.jsonl`. La commande lit les mêmes
fichiers que `status`, sans droits d'administrateur, et n'écrit rien.

```bat
kura-agent history                      :: résumé des 30 derniers jours, puis les 10 dernières exécutions
kura-agent history --days 90            :: autre période (1 jour à logging.history_days)
kura-agent history --since 2026-11-01   :: depuis une date (heure locale)
kura-agent history --job data           :: un seul job (ou une préparation : --prepare compta-db)
kura-agent history --failures           :: seulement les exécutions en erreur, garde-fou, avertissement ou annulées
kura-agent history --runs 50            :: nombre d'exécutions listées (0 : aucune, all : toutes)
kura-agent history --json               :: même contenu, en JSON
```

```text
SRV01 – 30 derniers jours (19/11 au 19/12), planification quotidienne 22:30

Exécutions      29 sur 30 prévues (1 manquée : 07/12, poste éteint ?)
Résultats       26 OK · 2 avertissements · 1 erreur · 0 garde-fou
Réussite        93 % (OK et avertissements, sur les exécutions prévues)
Plus long trou  2 j 0 h 53 sans sauvegarde réussie (du 06/12 22:47 au 08/12 23:40)
Durée           médiane 17 min · la plus longue 1 h 10 (08/12) · dernière 17 min

  Job      OK  Avert.  Erreur  Durée méd.  Tentatives  Envoyés/j
  data     29       0       0      12 min         1,0        214
  outlook  26       2       1       4 min         1,1          2

Préparation  OK  Erreur  Taille (début → fin)  Écart
compta-db    29  0       48,1 Mo → 52,4 Mo     +9 %

Dernières exécutions
19/12 22:30  OK      17 min  C:\ProgramData\Kura\logs\runs\2026-12-19_2230\run.log
18/12 22:30  OK      17 min  C:\ProgramData\Kura\logs\runs\2026-12-18_2230\run.log
17/12 22:30  AVERT.  16 min  outlook : 1 fichier ignoré · C:\ProgramData\Kura\logs\runs\2026-12-17_2230\run.log
…
```

- **Prévues** : déclenchements de la planification actuelle (`schedule`) sur la période, moins
  ceux tombés pendant une suspension (`kura-agent suspend`, notée dans `suspensions.jsonl` ; pour
  les suspensions d'avant cette version, `suspended_until` des exécutions). Un déclenchement sans
  exécution dans l'historique est **manqué** ; celui de moins de 15 min, ou dont l'exécution est
  en cours, n'est pas encore compté. Une exécution partie jusqu'à 5 min avant l'heure compte pour
  elle. Sans configuration lisible, la commande le signale et compte les exécutions faites.
- **Résultats et réussite** : pour chaque déclenchement, la dernière exécution complète lancée
  avant le suivant, si bien qu'un rattrapage (`run_if_missed`) ou une relance à la main compte
  pour l'exécution qu'il remplace. Réussite = OK et avertissements, divisés par les exécutions
  prévues (même règle que `last_success`). Les simulations (`--dry-run`) ne sont jamais
  comptées ; les exécutions partielles (`--job`) sont listées avec la mention « partielle »
  mais n'entrent pas dans le taux du poste.
- **Jobs à fréquence propre** (`every`, `days`) : un soir où le job n'était pas dû (`not_due`)
  n'entre pas dans ses statistiques et n'est pas cité par `--failures`. Avec `--job`, ce
  déclenchement n'est ni prévu ni manqué et la liste le marque « PAS DÛ » ; un soir sans aucune
  exécution (poste éteint) reste manqué, rien ne disant que le job n'y était pas dû.
- **Plus long trou** : plus grand écart entre deux `last_success` successifs, ou entre le
  dernier et maintenant (« en cours ») ; la dernière réussite d'avant la période sert de départ.
  Avec `--job`, `job_last_success` du job ; avec `--prepare`, les exécutions où la préparation a
  réussi.
- **Durées** : médiane plutôt que moyenne, pour qu'un premier envoi de plusieurs heures ne
  fausse pas le chiffre.
- **Jobs** : exécutions complètes et partielles ; « Avert. » compte aussi les jobs sautés
  (Outlook resté ouvert), « Erreur » les garde-fous et annulations ; « Tentatives » est la
  moyenne, « Envoyés/j » le nombre de fichiers envoyés divisé par la durée de la période.
- **Préparations** : première et dernière taille réussies de la période et l'écart, sans
  seuil ni jugement.
- **Période** : `--days` (30 par défaut) et `--since` s'excluent. Si l'historique commence après
  le début demandé (poste récent), la période est raccourcie et la commande l'écrit
  (« historique disponible depuis le 29/11/2026 ») au lieu de calculer un taux sur des jours
  sans données. `--job` et `--prepare` s'excluent ; un nom absent de l'historique est refusé
  avec la liste des noms connus.
- **Liste** : chemin du `run.log` tant que le dossier de l'exécution existe, « journal purgé »
  au-delà de `retention_days`. Heures locales du poste.
- **Lignes illisibles** (ancien format, coupure) : sautées et comptées en bas de la sortie,
  jamais une erreur. Un champ absent des anciennes versions (durées, tentatives) donne « – ».

Codes de sortie : 0 affiché ; 3 historique absent ou illisible ; 4 options refusées.

`--json` donne les mêmes valeurs en nombres bruts (secondes, octets, dates ISO 8601,
`success_rate` entre 0 et 1) : `schema` (1), `host`, `period` (`from`, `to`, `requested_from`,
`available_since` si raccourcie, `schedule`, `job`, `prepare`), `summary` (`planned` — `null` sans
planification connue —, `executed`, `missed`, `suspended`, `ok`, `warning`, `error`, `guard`,
`cancelled`, `success_rate`, `longest_gap` : `seconds`, `from`, `to`, `ongoing` ; `duration` :
`median_s`, `max_s`, `max_at`, `last_s`), `jobs` (`id`, `name`, `runs`, `ok`, `warning`, `skipped`,
`error`, `guard`, `cancelled`, `median_s`, `avg_attempts`, `uploaded`, `deleted`,
`uploaded_per_day`), `prepares` (`id`, `type`, `runs`, `ok`, `error`, `first_size`, `first_at`,
`last_size`, `last_at`, `change_pct`), `runs` (`run_id`, `started_at`, `ended_at`, `result` — celui
du job ou de la préparation avec `--job`/`--prepare` —, `exit_code`, `duration_s`, `partial`,
`message`, `log_dir` ou `log_purged: true`), `unreadable_lines`, `warnings`. Une valeur inconnue
est `null`. Un champ n'est jamais retiré d'une version à l'autre.

**Conservation.** L'historique et les journaux détaillés restent séparés, mais leurs durées sont
accordées :

```yaml
logging:
  retention_days: 90     # journaux détaillés (logs\runs\<date>)
  history_days: 365      # lignes de history.jsonl (365 par défaut, au moins retention_days)
```

Une ligne est retirée quand son exécution a plus de `history_days` jours, en fin d'exécution,
avec la purge des journaux ; `validate` refuse `history_days` inférieur à `retention_days` (un
journal détaillé a toujours sa ligne). Garde-fou de taille : au-delà de 20 000 lignes, les plus
anciennes sont retirées quand même, avec un avertissement dans `run.log` (une sauvegarde par
heure pendant 365 jours donne environ 8 760 lignes). À la mise à jour, un `history.jsonl`
existant est gardé tel quel (jusqu'ici limité aux 500 dernières exécutions) ; la nouvelle règle
s'applique à la prochaine exécution. Les exécutions notent désormais `partial: true` quand elles
sont lancées avec `--job` ; pour les lignes plus anciennes, `history` le déduit des jobs
configurés.

### Secrets : `kura-agent credentials`

`profile.aws_credentials`, `notify.report.url` et `notify.report.token` acceptent une référence
`credential:<nom>` vers le coffre de l'agent, pour ne laisser dans `config.yaml` ni clé d'accès, ni
jeton, ni URL de ping (qui suffit à envoyer un faux signal au check). `install` demande ceux qui
manquent ; pour en changer un ensuite, depuis une console d'administration :

```bat
kura-agent credentials set-aws wasabi            :: identifiant puis clé secrète Wasabi
kura-agent credentials set hc-url
kura-agent credentials set webhook --from-env WEBHOOK_TOKEN
kura-agent credentials list
kura-agent credentials delete webhook
```

Sous Windows, chaque secret est chiffré par DPAPI dans la portée de la machine (illisible copié
ailleurs) et rangé dans `C:\ProgramData\Kura\credentials\`, dont l'ACL n'autorise que SYSTEM et les
Administrateurs : la tâche (SYSTEM) et une console d'administration lisent les mêmes secrets, un
utilisateur ordinaire aucun. Les clés Wasabi passent à `aws.exe` par ses variables d'environnement,
jamais par la ligne de commande ni les journaux.

### Clé remise par la console : `kura-agent import`

La console [kura-ctl](https://github.com/E-C-G/kura-ctl) crée la clé du poste (limitée à son bucket,
sans droit de supprimer une version) et la remet dans un fichier `.kura` chiffré (AES-256-GCM,
clé dérivée par PBKDF2-SHA256), téléchargeable une seule fois et valable 72 h. Elle affiche une
seule fois son mot de passe, de la forme `K7QM-2XRT-9HWB-P4NC-VJ3F` (casse et tirets indifférents).
Sur le poste, depuis une console d'administration :

```bat
kura-agent import C:\Users\alice\Downloads\acme-srv01.kura
```

L'import vérifie que le paquet vise le bucket de la configuration installée, **essaie la nouvelle
clé auprès de Wasabi** (`head-bucket`) puis seulement la range dans le coffre sous le nom prévu
(`wasabi` par défaut) : une clé refusée ne remplace jamais celle qui sauvegarde. Si ce nom n'est
pas celui de `profile.aws_credentials`, l'import est refusé (`--force` pour passer outre) : la clé
serait rangée sans jamais servir. Le fichier est ensuite supprimé (`--keep` pour le garder). Une fois la sauvegarde
suivante réussie, confirmer l'installation dans la console, qui désactive alors l'ancienne clé.

La console prépare aussi un paquet « clé de signature seule » (type `signing_key`) : il ne porte
que la clé Ed25519 qui signe les certificats de PRA (voir plus bas), rangée sous `pra-signing` sans
toucher à la clé Wasabi ni à la configuration. `import` le range sans test auprès de Wasabi et
affiche l'empreinte de la clé publique, à comparer à celle de la console. Un paquet d'installation
complète peut porter la même clé ; `install --package` la range avec les autres secrets.

Le format est défini dans `pkg/pack`, importé par la console : un seul code fait foi des deux côtés.

## Ce que fait une exécution

1. Prend le verrou `run.lock` du dossier de données (une seule exécution à la fois, code 4
   sinon). Seuls l'agent et les administrateurs peuvent ouvrir ce fichier : un utilisateur ne
   peut pas le tenir pour bloquer les sauvegardes.
2. Sauf avec `--job` ou `--all`, ne garde que les jobs dus : un job avec `every` ou `days` qui n'est
   pas dû ce soir ne tourne pas et figure au bilan en `not_due` (voir
   [Fréquence et filtre par job](#fréquence-et-filtre-par-job)). Les pré-tâches et les préparations
   ne tournent que pour les jobs lancés.
   Les jobs sans `depends_on_pre_task` démarrent tout de suite, en même temps que la pré-tâche ; ceux
   qui en dépendent passent après elle (un report d'Outlook ne retarde donc qu'eux).
   Si un job qui en dépend est lancé : cherche `outlook.exe` dans toutes les sessions et, pour chaque
   session, fait afficher le préavis par l'icône puis fermer Outlook proprement (sinon attend le
   préavis) ; cherche de nouveau et arrête de force ce qui tourne encore (`force: true`), après avoir
   revérifié le nom de chaque processus. S'il reste ouvert, les jobs marqués `depends_on_pre_task`
   sont sautés (avertissement). L'icône relance Outlook là où il a été fermé dès que les jobs qui
   en dépendent sont finis et que les préparations qui en dépendent ont copié leur source.
3. Chaque source doit être un vrai dossier : une source qui est un lien symbolique ou une
   jonction est refusée (indiquer le dossier réel). Les liens **dans** une source ne sont jamais
   suivis : un utilisateur qui écrit dans une source ne doit pas pouvoir y faire entrer un
   fichier qu'il ne sait pas lire (coffre de l'agent, profil d'un autre compte). Sous Windows,
   la CLI AWS suit les jonctions malgré `--no-follow-symlinks` : avant chaque synchronisation,
   l'agent parcourt donc la source (sans rien suivre), relève chaque lien symbolique et chaque
   jonction (hors dossiers exclus) et les passe à `aws` en `--exclude` (journal du job : « lien(s)
   ou jonction(s) non suivi(s), exclu(s) »). Pendant la synchronisation, chaque fichier envoyé est
   contrôlé : s'il est passé par un lien apparu après le parcours, le job finit en erreur et le
   préfixe concerné est noté dans `quarantine.json` (dossier des données) : aucune restauration
   ne le sert (ligne de commande comprise, sauf `--include-quarantined` après examen), et
   `kura-agent status` l'affiche. Une quarantaine illisible n'est jamais réécrite et bloque
   les restaurations jusqu'à correction.
   Avec `vss.enabled` (Windows), la source est lue dans un cliché VSS pris juste avant : le
   parcours, la simulation et la synchronisation se font dans le cliché (voir
   [Clichés VSS](#clichés-vss-windows)).
   Pour chaque job avec `delete: true`, **avant chaque tentative** de synchronisation : vérifie la
   source, compte ses fichiers, simule (`--dryrun`) et bloque le job si la source semble vide ou si les
   suppressions prévues dépassent les seuils. La source est recomptée juste après la simulation,
   avant la synchronisation réelle : passée sous `min_source_files` entre-temps, le job est bloqué
   de même. Un job bloqué ne touche pas au bucket.
   - Tout job avec `delete: true` exige au moins 1 fichier dans sa source, même avec une section
     `guard` partielle.
   - `--force-deletes`, toujours avec un seul `--job`, lève les plafonds de suppressions (`max_deletes`,
     `max_delete_ratio`) pour ce job et cette exécution. Il ne lève jamais `min_source_files` : une
     source vide ou démontée ne se force pas ; si c'est voulu, baisser le seuil dans la configuration.
4. Lance `aws s3 sync` ; en cas d'erreur passagère (codes 1, 254, 255), 2 nouvelles tentatives à 5 min
   d'intervalle, chacune précédée du contrôle du point 3. Un job avec `locked_files` dont seuls
   des fichiers verrouillés tolérés ont manqué n'est pas retenté (voir « Fichiers verrouillés »).
5. Écrit `status.json`, ajoute une ligne à `history.jsonl`, purge les journaux de plus
   de `retention_days` et les lignes d'historique de plus de `history_days` (voir « Historique des
   exécutions »).

Dans `status.json`, `last_success` n'avance que si **tous** les jobs configurés ont réussi (OK ou
avertissement), ou n'étaient pas dus et restent à jour ; un job sauté ou une exécution partielle
(`--job`) ne compte pas. `job_last_success` donne la dernière réussite de chaque job,
`job_last_result` le résultat de son dernier passage réel et `job_since` la première exécution
qui l'a vu (point de départ du retard d'un job à fréquence propre qui n'a jamais réussi). `duration_s`, `phases`, `next_run`,
`suspended_until`, `machine`, `disks` et `warnings` (voir « Webhook générique ») y sont aussi,
quel que soit `include_machine`, comme dans `history.jsonl`, et
`guard_s` pour chaque job : la durée du parcours de la source et de la simulation se lit là
plutôt que dans `run.log` ; avec les clichés VSS, `snapshot` et `snapshot_error` par job et
`phases.snapshot_s`. `kura-agent status` affiche la durée, ses phases, la prochaine
exécution, la machine et l'espace libre de chaque volume.

Un job dont la source ne se résout pas sur la machine (`${PROFILE:bob}` d'un compte supprimé, variable
absente) finit seul en erreur : les autres jobs s'exécutent. `validate` et `install` le signalent.

Coût en temps : chaque tentative d'un job avec `delete: true` parcourt la source puis simule
(`--dryrun`, qui liste tout le préfixe du bucket) avant de synchroniser. Sur un gros volume, mesurer la
durée d'une nuit (`duration_s`, `guard_s` de `status.json`) et ajuster `max_duration`.

La déconnexion d'un utilisateur du serveur n'interrompt pas la sauvegarde ; Ctrl+C l'annule (code 6).
Dépasser `max_duration` termine l'exécution en erreur (code 2).

### Mise en veille et session verrouillée

Sous Windows, `run` demande au système de ne pas se mettre en veille tant que la sauvegarde, son
bilan et le test de restauration qui la suit ne sont pas finis (`PowerSetRequest`, visible avec
`powercfg /requests`). L'écran s'éteint et la session se verrouille comme d'habitude. Windows
passe outre dans deux cas :

- une veille demandée par l'utilisateur : capot fermé, bouton, menu Démarrer ;
- un PC en veille moderne (S0, voir `powercfg /a`) **sur batterie** : la demande tombe cinq
  minutes après le délai de veille. Brancher le PC à l'heure de la sauvegarde.

Si la machine s'endort quand même, la sauvegarde reprend au réveil : une tentative coupée par une
veille ne compte pas dans les nouvelles tentatives (trois de plus au maximum par job), et le bilan
le signale dans `warnings`, sans changer le résultat. Le temps de veille compte dans
`max_duration`.

L'agent ne réveille pas un PC déjà en veille à l'heure prévue : avec `run_if_missed`, la
sauvegarde part après le réveil.

### Fichiers verrouillés (`locked_files`)

Un logiciel qui garde ses fichiers ouverts en exclusif (base de gestion sur un serveur de bureau à distance,
classeur Excel ouvert) empêche la CLI de les lire : `upload failed: … AWS_ERROR_NO_PERMISSION`
(erreur d'ouverture **sur la machine**, pas un refus du bucket) ou `Skipping file … not
readable`. Sans réglage, le job finit en erreur (code 1 de la CLI, retenté deux fois) ou en
avertissement chaque soir où le logiciel est resté ouvert, et ces alertes masquent les vraies.

```yaml
  - id: data
    source: "E:/"
    destination: DATA
    locked_files:
      tolerate: ["GESTION/*", "*.xlsx"]   # motifs relatifs à la source, comme exclude
      remind_after: 7d                    # défaut 7d (« 168h » aussi accepté)
      max_files: 500                      # défaut 500
```

- Un fichier qui correspond à `tolerate` et que la CLI n'a pas pu **ouvrir sur la machine**
  ne compte pas : si rien d'autre n'a manqué, le job est OK, sans nouvelle tentative. Le
  message du job donne le nombre de fichiers tolérés ; le journal du job, leurs noms.
- Chaque fichier toléré est noté dans `locked.json` (dossier des données) avec la date du
  premier échec, jusqu'à ce qu'une synchronisation menée à son terme ne le trouve plus
  verrouillé (envoyé, ou inchangé depuis sa dernière copie).
- Au premier échec, l'agent vérifie qu'une copie existe dans le bucket (une liste
  `list-objects-v2` par dossier, droit `s3:ListBucket` de la clé du poste). **Aucune copie :
  avertissement tout de suite**, chaque soir, jusqu'à ce que le fichier parte. Si la liste
  échoue, la question reste ouverte pour l'exécution suivante.
- Un fichier toujours verrouillé `remind_after` après son premier échec met le job en
  **avertissement** (notification et bilan), chaque soir, jusqu'à ce qu'il parte.
- Jamais tolérés : un fichier verrouillé hors des motifs, un refus du bucket (`An error
  occurred (AccessDenied)…`), une erreur réseau, un fichier introuvable (nom trop long, lien
  cassé), et plus de `max_files` fichiers verrouillés d'un coup (erreur : verrouillage
  anormal). `tolerate: ["*"]` est refusé.
- La copie d'un logiciel ouvert pendant la sauvegarde peut mélanger des fichiers de dates
  différentes (ceux qu'il ne tient pas en exclusif partent, les autres non). `locked_files`
  évite les fausses alertes ; il ne remplace pas une copie faite logiciel fermé.
- Avec les clichés VSS (`vss.enabled`, Windows), un fichier ouvert en exclusif se lit dans le
  cliché et part : `locked_files` ne sert plus qu'en secours, les nuits où le cliché est
  impossible (le job lit alors en direct). Le garder sur les jobs qui en avaient besoin évite
  qu'une telle nuit tourne à l'erreur.

### Clichés VSS (Windows)

Sous Windows, l'agent peut lire les sources dans un **cliché VSS** (Volume Shadow Copy) pris
juste avant la synchronisation, et non sur le disque vivant. Un fichier ouvert en exclusif (base
de gestion, PST, classeur Excel) part alors tel qu'il était à l'instant du cliché, et tous les
fichiers d'un job datent du même instant.

```yaml
vss:
  enabled: true          # faux par défaut ; activé par le modèle Windows de kura-ctl
  timeout: 2m            # création d'un jeu de clichés ; défaut 2m, 30m au plus
  on_failure: read_live  # read_live (défaut) | error
jobs:
  - id: data
    source: "E:/"
    destination: DATA
    vss: false           # facultatif : ce job lit en direct
```

- **Un jeu de clichés par départ de jobs.** Au départ des jobs qui n'attendent aucune
  pré-tâche, avant les préparations, l'agent prend en une fois un cliché de chaque volume de
  leurs sources et de celles des préparations `zip`, `gpg` et `age` (même instant pour tous les
  volumes). Les jobs marqués `depends_on_pre_task` reçoivent un second
  jeu, pris une fois la pré-tâche finie : leur cliché est pris Outlook fermé (aucun cliché pour
  un job sauté). Chaque jeu est libéré dès que le dernier job qui le lit a fini, nouvelles
  tentatives comprises.
- **Sans writers.** Les clichés sont pris dans le contexte `VSS_CTX_FILE_SHARE_BACKUP` : aucun
  writer n'est appelé, la création ne dépend pas de l'état de SQL Server, Hyper-V ou du
  registre, et rien ne touche aux journaux ni à la chaîne de sauvegarde de SQL Server. Les
  fichiers ont la cohérence d'une coupure de courant : une base SQL Server se sauvegarde par
  l'export `db_export` ; Outlook et la plupart des logiciels de gestion n'ont pas de writer, leur
  fichier part dans l'état d'« après une coupure de courant », en général relisible mais sans
  garantie (les pré-tâches restent conseillées pour le PST). Les clichés sont non persistants
  et à libération automatique : Windows les supprime à la fin du processus, même après un arrêt
  brutal de l'agent. L'API VSS est appelée directement (`vssapi.dll`), sans outil externe.
- **Lecture.** La source devient `\\?\GLOBALROOT\Device\HarddiskVolumeShadowCopyN\<chemin>`
  pour le parcours du garde-fou, la simulation et la synchronisation ; les clés du bucket ne
  changent pas. Le journal du job (après la ligne de commande, qui montre la lecture), `locked.json`,
  `failed_files`, la quarantaine et les notifications citent le chemin d'origine. `run.log`
  note le chemin du cliché de chaque job.
- **Cliché impossible** (service VSS arrêté ou désactivé, délai dépassé, espace des clichés
  insuffisant, droits) : avec `on_failure: read_live`, le job lit en direct comme sans clichés
  et finit au mieux en avertissement « cliché impossible : … ; lecture directe » ; avec `error`,
  il finit en erreur sans rien envoyer. Aucun nouveau code de sortie : 1 ou 2.
- **Volumes sans clichés.** Partage réseau (`\\serveur\partage`), FAT32 ou exFAT (clé USB) :
  lecture directe, sans avertissement chaque nuit ; `validate` le signale une fois. Un autre
  volume monté dans un dossier de la source n'est pas dans le cliché du volume parent : c'est
  un point de reparse, que le parcours exclut déjà comme une jonction (rien n'est supprimé du
  bucket). Une source posée elle-même sur un volume monté prend le cliché de ce volume.
- **Fichiers que Windows retire des clichés** (`FilesNotToSnapshot` : `.ost` d'Outlook, index de
  recherche…) : c'est un writer qui les retire ; sans writers, ils restent dans le cliché (essai
  réel de la CI), et un job avec `delete: true` ne les supprime pas du bucket.
- **Bilan.** Par job, `snapshot` (`vss` ou `live`) et `snapshot_error` (pourquoi le cliché a été
  impossible) ; dans `phases`, `snapshot_s` (création et libération). `kura-agent status`
  affiche « cliché VSS » ou « lecture directe » par job, la fenêtre de détails de l'icône la
  liste des jobs lus dans un cliché. Sans section `vss`, ces champs sont absents.
- **Espace des clichés.** Sous Windows 10 et 11, il est partagé avec les points de
  restauration, et Windows efface les plus anciens s'il manque de place. `validate` et
  `vss test` avertissent quand l'espace maximal réservé aux clichés d'un volume des sources est
  sous 5 % de ce volume, avec la commande pour l'agrandir (`vssadmin resize shadowstorage`).
- **Droits.** La tâche planifiée tourne sous SYSTEM, qui a les droits nécessaires. Lancé à la
  main, `run` doit l'être en administrateur (console élevée), sinon le cliché est refusé.

`kura-agent vss test [--config FICHIER]` (console d'administration) prend et libère un cliché de
chaque volume des sources (même si `vss.enabled` est faux), affiche le chemin de chaque cliché,
la liste des writers et leur état (pour le diagnostic : les clichés de Kura n'en appellent aucun)
et l'espace des clichés de chaque volume. Codes : 0 ok, 1 avertissement (espace sous 5 %), 2
cliché impossible, 3 configuration.

### Sommes de contrôle et Wasabi

Depuis la version 2.23 (janvier 2025), la CLI AWS calcule par défaut une somme de contrôle
CRC et l'envoie **en fin de requête** (trailer). Wasabi ne la lit pas : les fichiers envoyés en
plusieurs parties (plus de 8 Mo) échouent en `Checksum Type mismatch … expected checksum Type:
crc32, actual checksum Type: null`. L'agent lance donc toujours `aws.exe` avec
`AWS_REQUEST_CHECKSUM_CALCULATION=WHEN_REQUIRED` et `AWS_RESPONSE_CHECKSUM_VALIDATION=WHEN_REQUIRED`
(somme de contrôle seulement quand l'opération l'exige, comme avant 2.23), et ne transmet plus
`profile.checksum_algorithm`, accepté mais ignoré. L'intégrité du transfert reste assurée par TLS.

### Coupures réseau

Une coupure de quelques dizaines de secondes au milieu du listage d'un gros dossier faisait
abandonner `aws` (« Could not connect to the endpoint URL ») après ses 3 essais par défaut, et
toute la passe était à refaire. L'agent lance `aws.exe` avec `AWS_RETRY_MODE=standard` et
`AWS_MAX_ATTEMPTS=10` : chaque requête est réessayée, avec une pause croissante plafonnée à
20 s, pendant environ 2 minutes. Au-delà, l'agent relance la commande entière (2 nouvelles
tentatives à 5 min d'intervalle, voir plus haut).

## Fréquence et filtre par job

Trois clés facultatives d'un job permettent de sauvegarder certains fichiers moins souvent que le
reste. Cas typique : un .pst d'Outlook de plusieurs Go change chaque jour, `aws s3 sync` le renvoie
en entier chaque nuit et le bucket en garde 90 versions (Wasabi facture de toute façon chaque
objet au moins 90 jours). Envoyé une fois par semaine, il n'en reste que 13.

```yaml
jobs:
  - id: data
    source: "E:/"
    destination: DATA
    delete: true
    exclude: ["*.pst", "*$RECYCLE.BIN*"]   # les .pst partent avec le job pst

  - id: pst
    source: "E:/"
    destination: PST/E                     # préfixe distinct : chaque --delete reste chez lui
    delete: true
    include: ["*.pst"]
    every: 7d
    days: [sat, sun]
    depends_on_pre_task: outlook.exe       # Outlook fermé seulement les soirs où pst est dû
```

| Clé | Sens |
| --- | --- |
| `include` | Seuls les fichiers qui correspondent à un motif sont pris (même syntaxe qu'`exclude`, `*.pst` à toutes les profondeurs, casse ignorée sous Windows) ; `exclude` s'applique ensuite |
| `every` | Intervalle minimal entre deux passages réussis : `7d`, `30d`, `12h`… Entre 1 h et 90 jours, pas plus court que la planification (24 h en `daily`, 7 jours en `weekly`) |
| `days` | Jours où le job peut tourner (`mon`…`sun`), compris dans `schedule.days` quand celui-ci est renseigné |

**Quand un job est dû.** La tâche planifiée reste unique : à chaque exécution, un job tourne si le
jour figure dans `days` (ou s'il n'y en a pas) et si sa dernière réussite est assez ancienne (ou
s'il n'a jamais réussi). `every` est un **intervalle minimal**, pas un rythme exact : le job peut
passer plus tard (jour hors `days`, serveur éteint). Un `every` en jours se compte en dates
locales : réussi samedi 22:47 avec `every: 7d`, le job est dû dès le samedi suivant, même à 22:30.
Un job en échec, bloqué ou sauté reste dû et retente à la prochaine exécution d'un jour de `days`.

**Lancements manuels.** `run` (tâche planifiée, ou *Sauvegarder maintenant* depuis l'icône) ne
lance que les jobs dus. `run --job ID` lance le job choisi même s'il n'est pas dû ; `run --all`
lance tous les jobs. Une réussite ainsi obtenue recale le prochain passage.

**Pas dû, à jour, en retard.** Un job pas dû figure au bilan en `not_due`, avec sa dernière
réussite et `next_due` (début du prochain jour possible) ; l'icône affiche dans son menu
« Mails : prochaine sauvegarde sam. 24/10 ». Il ne change ni le code de sortie ni la réussite
globale tant qu'il est **à jour**. Il ne l'est plus, et l'exécution finit en avertissement sans
faire avancer `last_success` (donc retard de l'icône et échec healthchecks), quand :
- son dernier passage réel a échoué (erreur, garde-fou, sauté) ;
- ou il n'a pas réussi depuis 2 × `every` (8 jours pour `days` seul), compté depuis sa dernière
  réussite, ou depuis `job_since` s'il n'a jamais réussi. Cas couvert : `days: [sat, sun]` sur un
  serveur éteint chaque week-end, rattrapé le lundi, qui sinon ne tournerait jamais sans alerte.

**Filtre et garde-fou.** Avec `include`, l'agent passe à `aws` `--exclude "*"`, puis un `--include`
par motif, puis les `--exclude` du job, puis ceux des liens et jonctions relevés dans la source,
toujours en dernier : aucun `--include` ne réintroduit un lien. `--delete` ne touche que les
fichiers du préfixe qui passent ces filtres. Le garde-fou compte les seuls fichiers retenus : un
job `include: ["*.pst"]` qui ne trouve aucun .pst est bloqué (au moins 1 fichier) et le bucket
n'est pas vidé. Deux jobs sur la même source doivent avoir des préfixes distincts (refusé sinon) ;
`validate` signale aussi les fichiers qui partiraient deux fois (un job avec `include`, l'autre
sans `exclude` de ces motifs). `include` ne s'emploie ni sur une source `${STAGING:<id>}` ni dans
`prepare` ; ces trois clés sont refusées par un agent plus ancien (mettre à jour l'agent avant la
configuration).

## Préparations : archive zip, export de bases, volumes Docker et chiffrement avant les jobs

Une préparation écrit, avant les jobs, un fichier que la synchronisation seule ne sait pas
sauvegarder proprement ; un job ordinaire l'envoie ensuite en prenant `${STAGING:<id>}` pour
source : archive zip (un dossier de dizaines de milliers de petits fichiers, ou à sauvegarder
d'un bloc), export de bases, chiffrement gpg ou age (voir plus bas).

```yaml
tools:                             # outils installés sur le poste, chemins absolus
  zip: "C:/Program Files/7-Zip/7z.exe"   # ou /usr/bin/zip (Info-ZIP)

prepare:
  - id: courrier
    type: zip
    source: "D:/Courrier"
    exclude: ["*.tmp"]
    level: deflate                 # deflate (défaut) | store
    on_locked: fail                # fail (défaut) | skip : fichier illisible laissé de côté, avertissement
    timeout: 1h                    # défaut 1 h
    depends_on_pre_task: outlook.exe   # facultatif (Windows) : attendre la fermeture d'Outlook

jobs:
  - id: courrier
    name: Courrier
    source: "${STAGING:courrier}"
    destination: COURRIER
    delete: true
```

- **Outils.** L'agent n'installe ni ne cherche aucun outil : `tools.zip` donne le chemin absolu
  d'Info-ZIP `zip` 3.0 ou plus (Linux, macOS) ou de 7-Zip `7z` 16.02 ou plus (seul accepté sous
  Windows). À l'installation, dans `validate` puis à chaque exécution, l'outil doit exister, donner
  une version reconnue, et ni lui ni ses dossiers parents ne doivent être modifiables par un autre
  compte que les administrateurs. Windows : propriétaire et droits de chaque dossier, tout le
  dossier de l'outil compris (7-Zip y charge `7z.dll`, `Codecs`, `Formats`), jonctions et entrées
  de droits non standard refusées, outil posé à la racine du volume refusé. Linux, macOS : root,
  sans écriture pour le groupe ni les autres, sans ACL étendue (Linux). Sinon un utilisateur ferait
  exécuter son code par l'agent. L'outil tourne avec un environnement réduit (aucune variable de
  l'agent).
- **Archive.** L'agent copie d'abord les fichiers retenus dans la zone de préparation : liens et
  jonctions jamais suivis, exclusions appliquées, dossiers de l'agent laissés de côté (comparés
  par identité de fichier), chaque fichier ouvert sous la source (`os.Root`) : un dossier remplacé
  par un lien pendant la copie ne mène jamais hors d'elle. L'outil archive cette copie, que seul
  l'agent peut modifier (`zip -y -nw -@`, `7z a -tzip -snl -spd @liste`) : il ne suit donc aucun lien
  posé par un utilisateur et ne charge rien d'un dossier qu'un utilisateur contrôle. L'archive est
  relue en entier (sommes CRC) et ne doit rien contenir d'autre ; avec `on_locked: fail`, aucun
  fichier ne doit manquer (fichier ou dossier illisible, nom impossible à passer à l'outil). Prévoir
  dans le dossier de données deux fois la taille de la source le temps de l'archive.
- **Clichés VSS** (Windows, `vss.enabled`) : la source d'un `zip`, et celle d'un `gpg` ou d'un
  `age` avec `source`, se lit dans un cliché pris avant les préparations et partagé avec les jobs
  qui démarrent en même temps : archive et synchronisation datent du même instant. Une
  préparation qui attend une pré-tâche lit le second jeu, pris Outlook fermé. Dans le cliché, un
  fichier ouvert en exclusif se lit : `on_locked` ne sert plus que les nuits où le cliché est
  impossible (lecture directe, préparation en avertissement « cliché impossible : … ; lecture
  directe », ou en erreur avec `vss.on_failure: error`). Les dossiers de l'agent restent hors de
  l'archive, reconnus aussi dans le cliché. `prepares[].snapshot` et `snapshot_error` au bilan,
  comme pour les jobs.
- **Espace disque.** La zone de préparation est sur le disque du dossier de données (`C:` sous
  Windows) : l'agent y garde toujours 2 Go libres. En dessous au départ, la préparation ne commence
  pas ; en cours de copie ou d'archive (contrôle toutes les 2 s), elle s'arrête, l'outil est arrêté,
  la copie et l'archive partielle sont effacées, et la préparation échoue avec l'espace restant.
- **Outlook.** Avec `depends_on_pre_task`, Outlook reste fermé le temps de la copie de la source
  seulement : il est relancé avant l'archive et l'envoi, qui ne lisent que la copie (sauf si un
  autre job en dépend encore).
- **Gros fichiers.** Un fichier produit par une préparation (archive, export, chiffré) de plus de
  10 Go donne un avertissement au bilan (code 1) : il repart en entier à chaque sauvegarde et
  chaque version est gardée 90 jours dans le bucket. Le scinder (plusieurs préparations, `databases`)
  ou espacer ses sauvegardes.
- **Nom stable.** Le résultat s'appelle toujours `<id>.zip` : l'historique vient des versions du
  bucket (90 jours) et `restore --at` s'y applique tel quel.
- **Zone de préparation.** `C:\ProgramData\Kura\staging` (SYSTEM et Administrateurs seuls),
  `/var/lib/kura/staging` (compte kura-agent, 0700) ; une préparation écrit dans `<id>.tmp`, renommé
  `<id>` une fois réussie ; chaque résultat est effacé après le dernier job qui l'envoie, et la
  zone est vidée au début et à la fin de chaque exécution, réussie ou non.
- **Échec.** Le job qui en dépend est sauté (code 2) : rien de partiel ni d'ancien n'est envoyé ;
  les autres jobs continuent. Une préparation ne tourne que si un job choisi en dépend (`run --job`),
  jamais en simulation. Résultat, nombre de fichiers et taille : `status.json`, `kura-agent status`,
  bilan (`prepares` dans le webhook), journal `prepare-<id>.log` de l'exécution.
- **Validation.** `${STAGING:x}` doit nommer une préparation, chaque préparation doit être envoyée par
  un job (directement, ou par le chiffrement de son résultat), `tools.zip` est obligatoire pour
  une préparation zip.

### Export de bases (`db_export`)

L'agent lance l'outil d'export du moteur, une base après l'autre, et écrit un fichier par base.
L'export est cohérent sans arrêter la base : une seule transaction de lecture (PostgreSQL,
MySQL), ou la sauvegarde native de SQL Server. Recharger un export dans la base reste le
travail de l'administrateur (`pg_restore`, `mysql`, `RESTORE DATABASE`).

```yaml
tools:
  pg_dump: "C:/Program Files/PostgreSQL/17/bin/pg_dump.exe"   # /usr/lib/postgresql/16/bin/pg_dump
  mysqldump: "C:/Program Files/MariaDB 11.4/bin/mariadb-dump.exe"   # ou mysqldump
  sqlcmd: "C:/Program Files/Microsoft SQL Server/Client SDK/ODBC/170/Tools/Binn/SQLCMD.EXE"

prepare:
  - id: compta-db
    type: db_export
    engine: postgresql             # postgresql | mysql (MySQL, MariaDB) | sqlserver (Windows)
    host: localhost                # défaut ; port : 5432 ou 3306 par défaut
    user: kura_backup              # rôle en lecture seule
    password: credential:compta-db # jamais en clair ; demandé par install
    databases: [compta]            # absent : toutes, sauf les bases système
    timeout: 1h

  - id: gestion-db
    type: db_export
    engine: sqlserver
    instance: 'localhost\SQLEXPRESS' # instance locale seulement ; défaut localhost
    databases: [Gestion]           # sans user : authentification Windows du compte SYSTEM
    verify: true                   # RESTORE VERIFYONLY après chaque sauvegarde

jobs:
  - id: compta
    source: "${STAGING:compta-db}"
    destination: BASES/COMPTA
  - id: gestion
    source: "${STAGING:gestion-db}"
    destination: BASES/GESTION
```

|  | PostgreSQL | MySQL, MariaDB | SQL Server (Windows) |
| --- | --- | --- | --- |
| Outil (`tools`) | `pg_dump` 12 ou plus, au moins la version du serveur ; `psql`, `pg_restore`, `pg_dumpall` du même dossier | `mysqldump` ou `mariadb-dump` ; `mysql` ou `mariadb` du même dossier | `sqlcmd` (ODBC, ou go-sqlcmd avec TCP activé sur l'instance) |
| Commande | `pg_dump --format=custom` | `--single-transaction --routines --triggers --events --hex-blob --no-tablespaces` (+ `--set-gtid-purged=OFF --column-statistics=0` pour MySQL 8) | `BACKUP DATABASE … WITH COPY_ONLY, CHECKSUM, INIT`, plus `COMPRESSION` hors éditions Express et Web |
| Fichier | `<base>.dump`, et `globals.sql` (rôles, sans mots de passe) | `<base>.sql.gz` (compressé par l'agent) | `<base>.bak` |
| Mot de passe | `PGPASSWORD` du seul processus lancé | fichier d'options de la zone de préparation, effacé après | `SQLCMDPASSWORD` du seul processus lancé |
| Sans `user` | socket local (`socket: /run/postgresql`), authentification `peer` du compte `kura-agent` | socket local (`socket: /run/mysqld/mysqld.sock`), `unix_socket` | authentification Windows du compte SYSTEM |
| Contrôle | en-tête `PGDMP`, puis relecture complète par `pg_restore` | dernière ligne `-- Dump completed` | sommes de contrôle (`CHECKSUM`) ; `RESTORE VERIFYONLY` avec `verify: true` |

- **Rôle dédié, en lecture seule.**
  PostgreSQL : `CREATE ROLE kura_backup LOGIN PASSWORD '…'; GRANT pg_read_all_data TO kura_backup;`
  (PostgreSQL 14 ou plus). MySQL, MariaDB : `CREATE USER 'kura_backup'@'localhost' IDENTIFIED BY '…';
  GRANT SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES, PROCESS ON *.* TO 'kura_backup'@'localhost';`.
  SQL Server : `CREATE LOGIN [NT AUTHORITY\SYSTEM] FROM WINDOWS;` puis, dans chaque base,
  `CREATE USER [NT AUTHORITY\SYSTEM]; ALTER ROLE db_backupoperator ADD MEMBER [NT AUTHORITY\SYSTEM];`
  (ou une connexion SQL dédiée, avec `user` et `password`).
- **Mot de passe** : `password: credential:<nom>` seulement ; `install` le demande s'il manque au
  coffre, `kura-agent credentials set <nom>` le change. Jamais en argument, jamais au journal.
- **Noms de fichiers** : le nom de la base ; un caractère qu'un système de fichiers refuserait
  est codé `%XX` (`L'Atelier` → `L%27Atelier.bak`). Deux bases qui ne différeraient que par la casse
  sont refusées. Le nom reste le même à chaque exécution : l'historique vient des versions du bucket.
- **SQL Server** écrit lui-même la sauvegarde : le temps de l'export, son compte de service
  (`NT SERVICE\MSSQL$<instance>`, et son compte de connexion s'il en a un propre) reçoit le droit
  d'écrire dans le seul dossier temporaire de la préparation ; ensuite l'agent reprend la propriété
  des fichiers (Administrateurs) et rétablit les droits de la zone. `COPY_ONLY` laisse intacte la
  chaîne de sauvegardes du client. Une base hors ligne (ou dans un autre état qu'`ONLINE`) est
  signalée en échec. Les commandes passent par `sqlcmd -b -x` : aucune substitution de variables,
  arrêt au premier échec ; noms de bases et chemins échappés.
- **PostgreSQL** : le nom de la base passe toujours entre apostrophes dans la chaîne de connexion
  (un nom contenant `=` ne peut pas désigner un autre serveur). `globals.sql` porte les rôles et
  tablespaces, à recréer avant de recharger un export sur un serveur neuf ; s'il ne peut pas être
  écrit, avertissement.
- **MySQL, MariaDB** : `--single-transaction` ne fige que les tables InnoDB ; les bases qui ont des
  tables MyISAM ou Aria sont signalées au journal. Utiliser l'outil du même éditeur que le serveur
  (`mariadb-dump` pour MariaDB).
- **Espace disque** : en plus de la réserve de 2 Go, l'espace libre doit dépasser de 20 % la taille
  du dernier export réussi (`prepare_last_size` dans `status.json`), sinon rien n'est lancé.
- **Échec** : une base en échec fait échouer la préparation (job sauté, aucun export ancien ou
  partiel envoyé) ; la sortie d'erreur de l'outil va au journal `prepare-<id>.log`. Les bases
  exportées s'affichent dans `kura-agent status` et `status.json` (`databases`).
- **`validate`** vérifie les outils et, pour une préparation avec `user`, se connecte et liste les
  bases qui seront exportées ; sans `user` (authentification du système), la connexion n'est
  vérifiée qu'à la première exécution, sous le compte de la tâche.

### Volumes Docker (`docker_volume`, Linux)

Une préparation `docker_volume` archive des volumes Docker nommés, chacun en `<volume>.tar.gz`,
pour Docker Engine sous Linux (démon root) ; Docker Desktop, Docker rootless, Podman et Windows
ne sont pas pris en charge. Par défaut (`pause: true`), les conteneurs en marche qui montent ces
volumes sont gelés (`docker pause`, gel des processus par le cgroup) le temps de la lecture, puis
dégelés : la copie est figée, comme après une coupure de courant, ce que les bases savent reprendre
(PostgreSQL, MySQL, MariaDB rejouent leur journal au démarrage).

```yaml
prepare:
  - id: appli
    type: docker_volume
    volumes: [appli_db, appli_uploads]   # noms des volumes (docker volume ls)
    exclude: ["*/cache/*"]               # chemins relatifs au volume
    pause: true                          # défaut ; false : lecture sans gel, avertissement
    max_pause: 15m                       # défaut 15 min : au-delà, lecture arrêtée, dégel, échec
    timeout: 1h
    # socket: /var/run/docker.sock       # défaut, avec pause
  - id: appli-chiffre
    type: age
    input: appli                         # chaque archive chiffrée au fil de l'eau
  - id: certificats
    type: docker_volume
    volumes: [traefik_certs]
    pause: false                         # rien à geler : lu sous data_root, sans l'API Docker
    # data_root: /var/lib/docker         # défaut, sans pause

jobs:
  - id: appli
    source: "${STAGING:appli-chiffre}"
    destination: DOCKER/APPLI
```

- **Gel.** Le volume est trouvé par l'API Docker (pilote `local` seulement, emplacement
  `…/volumes/<nom>/_data`). Les conteneurs en marche qui le montent sont notés dans
  `docker-paused.json`, puis gelés ; l'agent vérifie qu'ils le sont avant de lire. Un conteneur déjà
  en pause est laissé tel quel ; un conteneur arrêté n'a rien à geler. Le dégel se fait toujours :
  fin de lecture, échec, `max_pause` dépassé, annulation. Si l'agent est tué pendant le gel,
  l'exécution suivante dégèle d'abord les conteneurs encore en pause notés dans
  `docker-paused.json` et le signale (avertissement). Le bilan donne les conteneurs gelés et la
  durée du gel (`status.json`, `kura-agent status`).
- **Sans gel** (`pause: false`) : le volume est lu directement sous `data_root`, sans l'API Docker ;
  un conteneur peut écrire pendant la lecture, d'où un avertissement à chaque exécution. À réserver
  aux volumes que rien n'écrit (certificats, configuration).
- **Archive** écrite par l'agent : propriétaires numériques, droits, dates ; liens symboliques
  gardés comme liens (jamais suivis), liens physiques gardés ; tubes, sockets et périphériques
  laissés de côté (avertissement). Tout est lu sous le volume (`os.Root`). L'archive est relue en
  entier après le dégel. Un fichier changé pendant la lecture, ou un volume vide, donne un
  avertissement.
- **Socket.** Avec le gel, l'agent parle au socket de l'API Docker (`/var/run/docker.sock`, à root,
  groupe `root` ou `docker`, pas modifiable par tous). `kura-agent install` ajoute alors le groupe
  `docker` au seul service (`SupplementaryGroups=docker`) : c'est l'équivalent des droits root sur
  la machine, retiré à la réinstallation quand la configuration n'en a plus besoin. `validate`
  contrôle le socket, la version de l'API (1.41 ou plus), chaque volume et les conteneurs à geler.
- **Restaurer** : arrêter les conteneurs, puis, en root, extraire dans le volume
  (`tar -xzpf appli_db.tar.gz --numeric-owner -C /var/lib/docker/volumes/appli_db/_data`) et
  redémarrer.

### Mode système (`system`, Linux)

La synchronisation vers le bucket perd le propriétaire, le groupe, les bits spéciaux, les ACL et les
liens : des fichiers de `/etc` restaurés par un job ordinaire donnent une machine fausse (sudoers,
clés SSH, services). Une préparation `system` les archive d'un bloc, avec tout cela, pour remonter la
machine sur une installation neuve de la même distribution.

```yaml
prepare:
  - id: systeme
    type: system
    # paths: [/etc, /root, /usr/local, /opt, /var/spool/cron]   # valeurs par défaut
    # exclude: ["/opt/*/tmp/**"]           # en plus des exclusions par défaut
    manifest: [/home, /srv]                # droits des dossiers envoyés par un job ordinaire
    # timeout: 1h
  - id: systeme-chiffre
    type: age                              # obligatoire
    input: systeme

jobs:
  - id: systeme
    source: "${STAGING:systeme-chiffre}"
    destination: SYSTEME
    every: 24h                             # une archive par jour
  - id: home
    source: /home
    destination: HOME
  - id: srv
    source: /srv
    destination: SRV
```

- **Chiffrement obligatoire.** L'archive contient `/etc/shadow`, les clés SSH de la machine, `/root` et
  les mots de passe des services : sans préparation `age` qui la prend pour `input`, ou avec un job sur
  la version en clair, la configuration est refusée (`gpg` aussi). Elle est chiffrée au fil de la
  lecture : aucune copie en clair n'est écrite sur le disque, même en cas d'échec. Sans la clé privée
  age, elle est illisible : la garder hors de la machine.
- **Contenu.** `system.tar.gz.age` : chaque entrée avec son propriétaire et son groupe (numéros et
  noms), son mode et ses bits spéciaux, sa date à la nanoseconde, ses ACL POSIX, ses attributs
  `security.*` (capacités de fichiers, contexte SELinux) et `user.*` ; liens symboliques gardés comme
  liens, liens physiques gardés. Les attributs `trusted.*`, qui demandent `CAP_SYS_ADMIN`, ne sont
  **pas** sauvegardés. Tubes, sockets et périphériques sont laissés de côté. `system.json.age`, à côté :
  date, machine, distribution et version, noyau, dossiers, exclusions, nombre d'entrées, comptes et
  groupes cités, points de montage non traversés, fichiers modifiés pendant la lecture.
- **Dossiers.** Un dossier par défaut absent de la machine est ignoré ; un dossier de `paths` absent
  est une erreur. Un lien à la place d'un dossier est refusé (indiquer le dossier réel). L'archive ne
  traverse aucun point de montage : un disque monté sous `/opt` y figure comme un dossier vide, et se
  sauvegarde par un job ou par son propre chemin dans `paths`. Les données volumineuses (`/home`,
  `/srv`) et celles des services (`/var/lib`) restent à des jobs ordinaires, incrémentaux ; les bases
  et volumes Docker à `db_export` et `docker_volume`.
- **Exclusions toujours appliquées**, même si `paths` change : le coffre de Kura et la clé qui le
  chiffre (`/etc/credstore.encrypted`, `/var/lib/systemd/credential.secret`, `/run/credentials`), les
  dossiers de l'agent (`/etc/kura`, `/var/lib/kura`, `/var/log/kura`), reconnus aussi à leur identité
  de fichier, et les caches (`/root/.cache`, `**/__pycache__`, `/opt/**/cache`). Dans `exclude`, des
  chemins absolus ou des motifs qui commencent par `*` ; `*` prend n'importe quoi, `/` compris.
- **Manifeste des droits** (`manifest`). `/home` et `/srv`, souvent volumineux, partent par un job
  ordinaire : l'envoi reste incrémental et chaque fichier se restaure seul, mais les droits sont perdus.
  `rights.jsonl.gz.age`, à côté de l'archive, les garde : une ligne JSON par dossier (vide compris),
  fichier et lien symbolique, avec chemin, type, propriétaire et groupe (numéros et noms), mode, ACL,
  attributs `security.*`, cible des liens et numéro commun des liens physiques. Le contenu des fichiers
  n'y est pas ; leurs noms y sont, d'où le chiffrement. Chaque dossier doit être envoyé par un job (lui
  ou un dossier qui le contient), sinon la configuration est refusée. Les points de montage sont
  traversés, comme par la synchronisation ; `exclude` s'applique aussi. Un dossier absent ou une entrée
  illisible donne un avertissement, sans empêcher l'archive de partir.
- **Machine en marche.** Un fichier modifié, remplacé ou effacé pendant la lecture donne un
  avertissement au bilan (nombre seulement ; noms dans `run.log` et `system.json`). Un fichier ou un
  dossier illisible fait échouer la préparation : rien n'est envoyé.
- **Espace disque** : en plus de la réserve de 2 Go, l'espace libre doit dépasser de 20 % la taille de
  la dernière archive chiffrée.
- **Test de restauration.** L'agent n'a pas la clé privée : `verify` contrôle la structure des
  fichiers chiffrés et leur présence, pas le contenu de l'archive.
- **Restaurer** : `kura-agent restore --system`, voir
  [Remonter une machine](#remonter-une-machine--restore---system-linux). À la main, sans l'agent, en root,
  dans un dossier à part d'abord :

  ```sh
  age -d -i cle-privee.txt system.json.age                       # date, distribution, comptes
  mkdir /root/systeme && cd /root/systeme
  age -d -i cle-privee.txt /chemin/system.tar.gz.age \
    | tar -xzp --same-owner --acls --xattrs --xattrs-include='*'
  ```

  `--xattrs-include='*'` est nécessaire : sans lui, GNU tar laisse de côté les capacités de fichiers.
  Les propriétaires sont repris par leur nom quand le compte existe, sinon par leur numéro
  (`--numeric-owner` : toujours par numéro) ; les comptes cités par une ACL le sont toujours par
  numéro. Ne pas écraser `/etc/fstab`, `/etc/hostname` ni `/etc/machine-id` d'une machine neuve.

### Chiffrement (`gpg`, `age`)

Une préparation `gpg` ou `age` chiffre, pour une ou plusieurs clés publiques, le résultat d'une
préparation qui la précède (`input` : export ou archive) ou un fichier ou dossier du poste
(`source`). Le bucket ne reçoit que le chiffré : le bucket et sa clé, même volés ensemble, ne
suffisent plus à lire les données. L'agent ne détient jamais de clé privée et ne déchiffre rien.

```yaml
tools:
  gpg: "C:/Program Files (x86)/GnuPG/bin/gpg.exe"   # /usr/bin/gpg ; age : intégré, rien à déclarer

encryption:                        # destinataires par défaut
  gpg:
    recipients:
      - fingerprint: 0123456789ABCDEF0123456789ABCDEF01234567
        key: |
          -----BEGIN PGP PUBLIC KEY BLOCK-----
          …
          -----END PGP PUBLIC KEY BLOCK-----
  age:
    recipients:
      - age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p

prepare:
  - id: compta-db
    type: db_export
    engine: postgresql
    user: kura_backup
    password: credential:compta-db
  - id: compta-chiffre
    type: age                      # destinataires de encryption.age
    input: compta-db               # export chiffré au fil de l'eau, jamais en clair
  - id: courrier
    type: zip
    source: "D:/Courrier"
  - id: courrier-chiffre
    type: gpg
    input: courrier
    recipients:                    # remplacent ceux de encryption.gpg, ici seulement
      - fingerprint: 89ABCDEF0123456789ABCDEF0123456789ABCDEF
        key: |
          -----BEGIN PGP PUBLIC KEY BLOCK-----
          …
          -----END PGP PUBLIC KEY BLOCK-----
  - id: contrats
    type: age
    source: "D:/Contrats"          # fichier ou dossier du poste, chiffré fichier par fichier

jobs:
  - id: compta
    source: "${STAGING:compta-chiffre}"
    destination: BASES/COMPTA
  - id: courrier
    source: "${STAGING:courrier-chiffre}"
    destination: COURRIER
  - id: contrats
    source: "${STAGING:contrats}"
    destination: CONTRATS
```

- **Clair jamais envoyé.** Une préparation chiffrée (`input` d'un `gpg` ou d'un `age`) ne peut pas
  être la source d'un job, ni être chiffrée deux fois ; l'entrée précède toujours son chiffrement.
  Le clair est effacé dès qu'il est chiffré, ou si le chiffrement échoue. Un chiffrement dont
  l'entrée a échoué est en échec (ou sauté si elle a été sautée) ; le job qui l'envoie est sauté.
- **Destinataires.** Sans `recipients`, ceux de `encryption.gpg` ou `encryption.age` ; avec, les
  siens seulement (sans fusion). Aucun destinataire nulle part : refusé. Une clé de `encryption`
  qu'aucune préparation n'utilise : avertissement de `validate`. Chaque fichier est lisible par
  chacune des clés. Les clés privées sont gardées par le client seul : ni l'agent, ni la console,
  ni l'éditeur n'en détiennent, et personne d'autre ne peut déchiffrer. Le client en garde une
  copie hors ligne (ou déclare une seconde clé à lui) : perdre toutes les clés privées rend les
  sauvegardes illisibles, sans recours.
- **age**, intégré à l'agent (`filippo.io/age`, rien à installer) : clés `age1…`, hybrides
  post-quantiques `age1pq1…` (pas mêlées à des clés classiques), ou SSH (`ssh-ed25519`, `ssh-rsa`).
  Une identité privée (`AGE-SECRET-KEY-…`) ou une clé matérielle (plugin) est refusée à la lecture
  de la configuration. Un export de base passe directement dans le chiffrement (compressé avant pour
  MySQL) : seul `<base>.dump.age` ou `<base>.sql.gz.age` est écrit ; le contrôle se fait en route
  (code de sortie, en-tête `PGDMP` ou dernière ligne `-- Dump completed`), la relecture par
  `pg_restore` demandant le clair. SQL Server écrit sa sauvegarde lui-même : elle est chiffrée puis
  effacée aussitôt. Déchiffrer : `age --decrypt -i identite.txt compta.dump.age > compta.dump`.
- **gpg** (GnuPG 2.2 ou plus, Gpg4win sous Windows ; outil vérifié comme les autres) : trousseau
  propre à la préparation, dans la zone de préparation, recréé à chaque exécution depuis la
  configuration, sans démon (`--no-autostart`) ; aucun trousseau d'utilisateur n'est lu ni modifié.
  Chaque clé importée doit avoir l'empreinte déclarée (une clé non déclarée dans le bloc fourni est
  refusée), n'être ni révoquée ni expirée et avoir une sous-clé de chiffrement valide ; une clé qui
  expire dans les 30 jours donne un avertissement. Chiffrement par `--trust-model always` (seules les
  clés déclarées sont dans ce trousseau), `--compress-algo none` pour un fichier déjà compressé ;
  puis `gpg --list-packets` doit montrer un paquet de chiffrement pour chaque clé déclarée et aucun
  autre. Déchiffrer : `gpg --decrypt courrier.zip.gpg > courrier.zip`, ou Kleopatra.
- **Source** : fichier ou dossier, chiffré fichier par fichier sous le même nom suivi de `.age` ou
  `.gpg`, arborescence gardée ; chaque fichier ouvert sous la source (`os.Root`), liens et jonctions
  jamais suivis, dossiers de l'agent refusés ou laissés de côté. Un fichier illisible fait échouer
  la préparation.
- **Bilan** : destinataires (empreintes gpg, clés age) dans `status.json` (`recipients`),
  `kura-agent status` et le journal. `validate` monte le trousseau gpg dans un dossier temporaire et
  vérifie chaque clé.
- **Restaurer** un fichier chiffré rend le `.gpg` ou le `.age` : le déchiffrement se fait hors du
  poste, ou sur le poste par celui qui détient la clé privée.

## Nouvelles versions : `kura-agent self-update`

```text
kura-agent self-update [--version vX.Y.Z] [--channel CANAL] [--yes] [--config FICHIER]   installe (administrateur)
kura-agent self-update --to-stable [--yes]                             dernière stable, même plus ancienne
kura-agent self-update --rollback                                      remet la version précédente
kura-agent self-update --check [--version vX.Y.Z] [--channel CANAL] [--json]   recherche seule, sans droits
```

`self-update` met à jour l'agent **installé** (`C:\Program Files\Kura`, `/usr/bin` pour le paquet
deb, sinon `/usr/local/bin`), pas forcément l'exécutable lancé : un agent plus récent téléchargé
à côté peut donc mettre à jour une installation ancienne. Déroulé :

1. droits d'administrateur (invite « Exécuter en tant qu'administrateur », `sudo`) ;
2. verrou `run.lock` : refus pendant une sauvegarde ; une sauvegarde planifiée qui tombe pendant
   la mise à jour attend sa fin (10 min au plus) au lieu d'être perdue ;
3. recherche et vérification de la release (ci-dessous), version visée 0.10.0 au moins et plus
   récente que la version installée ; espace libre d'au moins trois fois l'archive ;
4. confirmation (`--yes` hors d'un terminal) ;
5. téléchargement dans un dossier réservé aux administrateurs (`C:\Program Files\Kura\.update`,
   `/var/cache/kura-update`, `…/Kura/update` sous macOS), empreinte comparée à l'attestation,
   extraction des seuls exécutables, version annoncée par le nouvel exécutable contrôlée ;
6. remplacement : chaque exécutable renommé en `.old` (gardé pour `--rollback`), le nouveau mis à
   sa place ; Windows remplace ainsi `kura-agent.exe` et `kura-agentw.exe` même en cours
   d'exécution, puis relance les icônes ouvertes (lancé depuis `C:\Program Files\Kura` ;
   sinon, elles passent à la nouvelle version à la prochaine ouverture de session). Paquet
   deb : `dpkg -i` ;
7. finalisation par la nouvelle version (`self-update --finish`) : elle relit la configuration
   installée. Refus : retour automatique à l'ancienne version (code 6).

Configuration, secrets et planification ne sont pas touchés. L'état est dans `update.json` du
dossier de données (`kura-agent status` l'affiche) et le déroulé dans `update-<date>.log` du
dossier des journaux. Une coupure pendant le remplacement est reprise par la commande suivante
(`self-update`, ou `run` sous Windows et macOS), qui remet la version précédente.

Après chaque sauvegarde réelle, au plus une fois par 24 h, `run` cherche une version plus récente
(sans rien télécharger) et la note dans `update.json` ; `kura-agent status` l'annonce.

### Canal de mise à jour

Chaque poste suit un canal, réglé dans sa configuration ; absent, c'est `stable` :

```yaml
update:
  channel: beta        # stable (défaut), beta ou pre-release
```

| Canal | Versions reçues | Pour |
| --- | --- | --- |
| `stable` | `0.31.0` | tous les postes |
| `beta` | les mêmes, plus `0.31.0-beta.1` et `0.31.0-rc.1` : fonctions terminées, à éprouver | quelques postes volontaires |
| `pre-release` | les mêmes, plus `0.31.0-alpha.1` : développement en cours | machines d'essai |

L'agent propose la version la plus élevée de son canal, dans l'ordre `alpha.2` < `alpha.10` <
`beta.1` < `rc.1` < version finale : un poste en beta passe donc à la stable dès qu'elle sort. En
`stable`, il lit seulement `/releases/latest` ; dans les deux autres canaux, il lit aussi les 30
dernières releases. Le canal décide de ce qui est proposé, jamais du moment de l'installation, et les
contrôles d'attestation sont les mêmes partout. Changer de canal ne compte pas comme un
affaiblissement de la protection (EVO-31).

- `--channel beta` : canal pour cette seule commande, sans toucher à la configuration ;
- `--version v0.31.0-beta.1` : accepté si le canal du poste, ou `--channel`, couvre cette version ;
- une autre valeur est refusée par `validate` (code 3) ; `self-update`, qui lit cette section même
  quand le reste du fichier est invalide, suit alors `stable` avec un avertissement ;
- `update.json` garde le canal de la dernière recherche : après un changement de canal, la version
  notée est oubliée et la recherche refaite à la sauvegarde suivante, sans attendre 24 h ;
- `status`, `self-update --check` et l'icône affichent le canal quand il n'est pas `stable` :
  « version 0.31.0-beta.2 disponible (canal beta) ». `--check --json` ajoute `channel` (absent en
  stable) et `waiting`.

**Retour vers stable**, de deux façons :

1. attendre (défaut) : le canal remis à `stable`, l'agent garde sa beta, ne reçoit plus de préversion
   et passe à la première stable plus élevée. `status` l'écrit : « 0.31.0-beta.2 installée, en attente
   de la prochaine stable » ;
2. tout de suite : `self-update --to-stable` installe la dernière stable, même plus ancienne. C'est la
   seule commande qui descend de version ; elle demande une confirmation (`--yes` hors d'un terminal).
   Elle ne change pas `update.channel` : le remettre à `stable`, sinon le canal repropose ses
   préversions.

Avant une descente ou un `--rollback`, la version visée relit la configuration installée avec ses
propres règles, depuis le dossier de travail. Si elle la refuse (champ apparu depuis, par exemple
`update.channel`), rien n'est remplacé et le message nomme le champ (code 4) : le retirer par
`config apply`, puis relancer.

Un agent qui ne connaît pas encore `update.channel` refuse une configuration qui contient ce champ
(`config apply` ne change alors rien) et n'installe aucune préversion : le mettre d'abord à jour en
stable.

### Vérification des releases

Une release n'est acceptée que si elle est publiée, pas un brouillon, d'un tag que le canal couvre,
marquée « pre-release » sur GitHub si et seulement si son tag porte un suffixe, **immuable** (réglage « releases immuables » du dépôt), et si son **attestation de release** couvre
l'archive : GitHub signe pour chaque release immuable la liste des fichiers avec leur empreinte
SHA-256, le tag et le commit. L'agent la récupère par l'API des attestations et la vérifie avec
`sigstore-go`, comme `gh release verify` : certificat jusqu'à la racine de confiance de GitHub
embarquée (`internal/selfupdate/github_trusted_root.json`), horodatage signé par GitHub, identité
`https://dotcom.releases.github.com`, puis dépôt, tag, nom et empreinte de l'archive.

GitHub ajoute une autorité à sa racine environ tous les six mois. Le workflow
`trust-root.yml` compare chaque semaine la copie embarquée à celle du dépôt TUF de GitHub
(`scripts/check-trust-root.py`) ; quand elle est périmée, il échoue, ouvre une issue et
publie la racine à jour en artefact (`github-trusted-root`) : la copier dans
`internal/selfupdate/` et publier un agent. `release.yml` fait le même contrôle et refuse de
publier avec une racine périmée.

Un agent dont la racine ne connaît pas l'autorité qui a signé une release la refuse :
`attestation … invalide : signature : failed to verify timestamps … pkcs7: No certificate for
signer`. Ce fut le cas des agents 0.21.0 et plus anciens face aux releases signées depuis
novembre 2026 (corrigé en 0.21.1). Il se met à jour **une fois à la main**, par un agent plus
récent qui connaît la nouvelle autorité :

- Windows : télécharger `kura-agent_<version>_windows_amd64.zip` de la release, vérifier son
  empreinte (`certutil -hashfile <zip> SHA256`, à comparer à `SHA256SUMS` et à l'empreinte
  affichée par GitHub), décompresser, puis en console d'administration dans ce dossier :
  `.\kura-agent.exe self-update`. Le nouvel exécutable vérifie l'attestation avec sa racine et
  met à jour l'agent installé dans `C:\Program Files\Kura` ;
- Ubuntu : `sudo apt install ./kura-agent_<version>_<arch>.deb` (empreinte vérifiée de même) ;
- macOS : même principe que Windows, avec l'archive `darwin`, `sudo ./kura-agent self-update`.

Les mises à jour suivantes repassent par `self-update` comme d'habitude.

Codes de sortie : 0 mis à jour, à jour (ou version de développement) · 3 version plus récente
disponible (`--check`) · 4 refusé (droits, sauvegarde en cours, version, confirmation, espace,
configuration refusée par la version plus ancienne) ·
5 recherche, téléchargement ou vérification en échec (rien n'est modifié) · 6 nouvelle version en
échec, ancienne remise · 7 retour arrière impossible : réinstaller la version indiquée à la main.

Proxy : la tâche planifiée tourne sous le compte système, sans le proxy de l'utilisateur.
`update.proxy` dans la configuration (`http://proxy.example.com:3128`, sans identifiants) ;
sinon les variables `HTTPS_PROXY` / `NO_PROXY` de l'environnement. Seule la section `update`
est lue : une configuration invalide n'empêche pas la recherche.

## Restaurer : `kura-agent restore`

Le bucket garde, grâce au versioning, chaque version remplacée ou supprimée pendant 90 jours
(cycle de vie du modèle de bucket). `restore` lit ces versions avec la clé du poste
(`profile.aws_credentials`, droits `ListBucketVersions` et `GetObjectVersion`) et le SDK AWS pour
Go, sans passer par la CLI. Console d'administration (`sudo` sous Ubuntu et macOS). Rien n'est
jamais écrit dans le bucket : seules des lectures partent.

```powershell
# historique d'un fichier : date, taille, version actuelle, suppression
kura-agent restore "C:\Users\alice\Documents\Factures\2026.pdf" --versions

# ce qui serait restauré : un dossier tel qu'à la dernière sauvegarde, ou à une date
kura-agent restore "D:\Projets\Clients" --list
kura-agent restore "D:\Projets\Clients" --list --at 2026-10-20          # fin de journée
kura-agent restore "D:\Projets\Clients" --list --at "2026-10-20 18:00"  # heure locale

# restaurer dans un dossier à part
kura-agent restore "D:\Projets\Clients" --at 2026-10-20 --to "E:\Restauration"
kura-agent restore "C:\Users\alice\Documents\Factures\2026.pdf" --to "E:\Restauration"
kura-agent restore --all --at 2026-10-20 --to "E:\Restauration" --yes   # tous les jobs

# remettre en place les fichiers supprimés par erreur (ceux qui existent sont laissés)
kura-agent restore "D:\Projets\Clients" --at 2026-10-20 --in-place --list   # le plan, sans rien écrire
kura-agent restore "D:\Projets\Clients" --at 2026-10-20 --in-place
# revenir à l'état du 20 : remplacer aussi ce qui a changé, l'actuel gardé à côté
kura-agent restore "D:\Projets\Clients" --at 2026-10-20 --in-place --replace
```

Le chemin est rattaché au job dont la source le contient (la plus précise si des sources
s'imbriquent) ; sa clé dans le bucket est la destination du job suivie du chemin relatif. Sous
Windows la casse est ignorée, comme sur le disque. L'état à une date retient, fichier par fichier,
la dernière version enregistrée au plus tard à cette date ; un fichier supprimé à cette date n'y
figure pas. `--list` signale ce qui a changé depuis (« modifié depuis », « supprimé du poste le… »)
et les noms qu'une restauration refuserait (`..`, noms réservés de Windows, caractères interdits,
deux noms qui ne diffèrent que par la casse). Au-delà de 90 jours, l'état peut être incomplet : un
avertissement le rappelle. `--json` pour un traitement automatique.

**`--to DOSSIER`** : un dossier absent (créé) ou vide, hors des sources des jobs (la copie
partirait sinon à la sauvegarde suivante). Un dossier restauré y arrive sous son nom
(`E:\Restauration\Clients\…`), un fichier directement, et avec `--all` chaque job dans un
sous-dossier nommé d'après lui. Avant toute lecture : résumé (fichiers, volume, date de l'état,
destination, espace libre), espace libre comparé au volume avec 10 % de marge, puis confirmation
(`--yes` obligatoire hors d'un terminal). Ensuite :

- 8 fichiers lus à la fois ; chacun est écrit dans un fichier temporaire du dossier final, sa
  taille comparée à celle de la version (et son empreinte MD5 pour un envoi en une partie), puis
  renommé à son nom ; rien n'est jamais écrasé ;
- toutes les écritures passent par `os.Root` : rien ne sort de la destination, et un lien
  symbolique ou une jonction rencontré arrête le fichier concerné (signalé en échec) ;
- un fichier restauré porte la date de la sauvegarde qui l'a envoyé (la CLI AWS ne garde pas la
  date d'origine) ; le bucket ne garde pas non plus les droits : dans un dossier à part, les
  fichiers (de tous les comptes, avec `--all`) sont **réservés aux administrateurs** (Windows :
  SYSTEM et Administrateurs seuls ; Ubuntu et macOS : root, 0600, dossiers 0700), à remettre
  ensuite à leur propriétaire (`icacls`, `chown`) ou à restaurer en place ;
- interrompue (Ctrl+C, coupure) ou terminée avec des fichiers en échec, la restauration laisse
  `.kura-restore.json` et `.kura-restore.done` dans la destination : la même commande relancée
  saute ce qui est fait et ne relit que le reste ; une autre restauration vers ce dossier est
  refusée. Terminée sans échec, ces deux fichiers disparaissent.

**`--in-place`** : remet sous la source de leur job les fichiers absents (supprimés par erreur) ;
ceux qui existent sont laissés. Avec **`--replace`**, un fichier présent est comparé à la version
(taille, puis empreinte : MD5, ou MD5 des parties de 8 Mio pour un gros fichier envoyé en
plusieurs parties) ; s'il diffère, il est remplacé et l'actuel gardé à côté sous
`nom.avant-restauration-AAAAMMJJ-HHMM`. Un fichier ouvert par une application (Outlook et son
`.pst`) n'est pas remplacé : il est signalé en échec et rien ne change ; le restaurer avec
`--to`, Outlook fermé ensuite pour le remettre. La restauration en place prend le verrou de la
sauvegarde (`run.lock`) : refusée si une sauvegarde tourne, et la sauvegarde planifiée qui tombe
pendant la restauration se termine en « déjà en cours » (rattrapage selon `run_if_missed`).
`--list` avec `--in-place` montre le plan (remis, remplacés, laissés) sans prendre le verrou.
Relancée, la même commande ne refait que ce qui manque. Droits : un fichier **remplacé** reprend
ceux de l'actuel (Windows : son ACL, protection contre l'héritage comprise ; Ubuntu et macOS :
mode, propriétaire et groupe). Un fichier **remis** (absent) prend, sous Windows, les droits du
dossier qui le reçoit ; sous Ubuntu et macOS, le propriétaire et le groupe de ce dossier, en
0600 (dossiers créés 0700) : jamais lisible par tous. Un fichier système qui demandait d'autres
droits (`/etc/passwd`, contenu d'un site web…) est à corriger après coup. Les préfixes en
quarantaine sont refusés, sauf `--include-quarantined`.

Journal : `restore-AAAAMMJJ-HHMMSS.log` dans le dossier des journaux, une ligne par fichier
(`OK`, `REMPLACÉ`, `PRÉSENT`, `IDENTIQUE`, `DÉJÀ`, `REFUSÉ`, `ÉCHEC`, avec version, date et
taille), la commande et le compte.
`kura-agent status` affiche la dernière restauration. Chaque restauration est signalée au bilan
(voir le webhook ci-dessus) ; `--versions` et `--list` ne le sont pas.

Chaque compte de l'icône peut aussi restaurer ses propres fichiers depuis l'icône, sans droits
d'administrateur (voir « L'icône »).

Codes de sortie : 0 restauration faite, ou rien à restaurer · 1 restauration partielle ou
interrompue (relancer la même commande) · 3 configuration illisible, chemin hors des sources des
jobs, clé absente · 4 refusé (droits, options, destination, confirmation, espace disque) ·
5 bucket injoignable ou clé refusée, rien n'a été écrit.

### Remonter une machine : `restore --system` (Linux)

Remet en place l'[archive du système](#mode-système-system-linux), puis `/home` et `/srv` par leur job,
puis leurs droits. La machine doit déjà être installée avec la **même distribution**, l'agent installé
avec la configuration de la machine à remonter, et la clé privée age à portée de main. En root. Suspendre
d'abord la sauvegarde planifiée (`kura-agent suspend 24h`) : la machine neuve enverrait sinon son propre
système par-dessus (les versions d'avant restent, `--at`).

```sh
sudo kura-agent restore --system --list [--at DATE]          # contenu de l'archive, sans rien écrire
sudo kura-agent restore --system --list --in-place           # ce qui changerait sur cette machine
sudo kura-agent restore --system --in-place                  # sur la machine elle-même
sudo kura-agent restore --system --to /mnt/neuf              # vers une machine montée à part
```

Déroulé, avec un arrêt avant chaque étape qui écrit :

1. **Contrôles.** La clé privée age est demandée (non affichée), ou lue dans `--identity FICHIER` : clé age ou
   clé SSH sans phrase de passe. Elle n'est jamais gardée. L'archive est téléchargée dans
   `/var/lib/kura`, toujours chiffrée, et effacée à la fin. La distribution et sa version (majeure ; `24.04` en
   entier pour Ubuntu) doivent être celles de l'archive, sinon arrêt, sauf `--force-distribution`.
2. **Aperçu.** Date et empreinte SHA-256 de l'archive, entrées à créer, à remplacer, déjà identiques, comptes
   absents. Toute l'archive est lue avant la première écriture : tronquée, modifiée, avec un chemin absolu,
   un `..`, une entrée hors des dossiers annoncés ou un fichier du coffre, elle est refusée en entier.
   **Comparer la date avec l'historique de la machine** : qui détient la clé du bucket et la clé publique age
   peut fabriquer une archive valide.
3. **Système.** Avec `--in-place`, le nom de la machine est à retaper, même avec `--yes`, et le verrou de la
   sauvegarde est pris. Un fichier identique est laissé ; un fichier au même contenu retrouve ses droits ; un
   fichier différent est remplacé d'un coup, l'actuel gardé à côté en **`<fichier>.kura-avant`** (puis
   `.kura-avant.2` : une copie n'est jamais écrasée). Un fichier absent de l'archive n'est pas effacé.
4. **Données.** Les dossiers du manifeste reviennent par leur job comme avec `restore --in-place` : fichiers
   absents seulement, `--replace` pour remplacer aussi ceux qui diffèrent. Le manifeste remet ensuite
   propriétaires, modes, ACL et attributs, recrée les dossiers vides et les liens, et refait les liens
   physiques. Il ne touche jamais au contenu d'un fichier, ni à un fichier qui a un autre nom inconnu de lui.
5. **Fin.** Liste des vérifications avant de redémarrer (UUID de `fstab`, réseau, `sshd -t`, `visudo -c`,
   services), journal `restore-….log` et ligne au bilan.

- **Identité.** `/etc/fstab`, `/etc/hostname` et `/etc/machine-id` déjà présents ne sont remplacés qu'avec
  `--include-identity`. Sinon la version de l'archive est posée à côté, en `.kura-archive`, lisible par root
  seul.
- **Propriétaires** (`--owners`). `by-name`, par défaut sur une autre machine : chaque compte est retrouvé par
  son nom, même s'il a un autre numéro, ACL comprises. Les comptes de la machine restent alors les siens :
  `/etc/passwd`, `group`, `shadow`, `gshadow`, `subuid` et `subgid` ne sont pas remplacés (version de l'archive en
  `.kura-archive`), car ses autres fichiers portent ses numéros. Un compte absent est listé ; ses fichiers
  restent à root, sans bit setuid, et il sort des ACL : le créer, puis relancer la même commande.
  `by-number`, par défaut sur la même machine (même `machine-id`, mêmes numéros) ou dans un dossier sans
  comptes : numéros et comptes de l'archive.
- **Liens.** Jamais suivis : un lien qui occupe la place d'un dossier de l'archive est mis de côté en
  `.kura-avant`. Avec `--to`, un lien relatif qui remonterait au-dessus de la racine n'est pas créé, et signalé.
- **`.kura-avant` à effacer** une fois la machine vérifiée : certains services lisent tous les fichiers
  d'un dossier (`sites-enabled` de nginx, `interfaces.d`).
- **Points de montage** : un fichier monté (`/etc/resolv.conf` d'un conteneur) ne peut pas être remplacé ; il est
  signalé en échec.
- **Interrompue**, la même commande relancée ne refait que ce qui manque.

Codes de sortie : ceux de `restore` ; 1 aussi quand l'étape des données a été refusée à la confirmation. Au
bilan, les données forment une première ligne et le système une seconde, avec `system` (voir le webhook).

### Tester la restauration : `kura-agent verify`

Le bilan de chaque nuit dit « la synchronisation a réussi », pas « ce qui est dans le bucket se
relit ». `verify` le prouve à intervalle régulier : il relit depuis le bucket un échantillon des
dernières versions, dans un dossier temporaire réservé à l'agent, contrôle chaque fichier et
chaque résultat de préparation, mesure la durée et le débit, garde le résultat sur le poste et
l'envoie au bilan. Comme `restore`, il ne fait que des lectures (`ListBucketVersions`,
`GetObjectVersion`, clé du poste, SDK AWS) et ne touche ni aux sources ni à la zone `staging`.
Console d'administration (`sudo` sous Linux et macOS).

```sh
kura-agent verify                    # test maintenant, dû ou non
kura-agent verify --job compta       # un ou plusieurs jobs seulement (aucun bilan envoyé)
kura-agent verify --plan             # inventaire et échantillon, sans rien télécharger
kura-agent verify --json             # résultat en JSON (format de verify.json)
kura-agent verify --last             # dernier résultat, sans refaire le test
kura-agent verify --certificate      # test, puis certificat de PRA signé s'il est réussi ou partiel
```

Configuration (section facultative, ajoutée au format `version: 1`) :

```yaml
verify:
  every: 7d               # de 1d à 90d, 7d par défaut ; off : jamais planifié, commande manuelle seule
  sample_files: 20        # fichiers tirés au hasard par job de fichiers (0 : aucun, ces jobs finissent partiels)
  max_bytes: 5GB          # plafond téléchargé par test
  jobs: [compta, data]    # facultatif ; absent : tous les jobs
  timeout: 2h             # défaut 2 h
  certificate: true       # facultatif : chaque test planifié réussi ou partiel produit un certificat de PRA
  report:                 # facultatif ; absent : notify.report (voir plus bas)
    type: healthchecks
    url: credential:hc-verify   # URL de ping du check du test, rangée dans le coffre
```

Sans section `verify`, aucun test n'est planifié et la commande manuelle prend ces valeurs par
défaut. Le maximum de 90 jours suit la durée de garde des versions du bucket. `validate` vérifie
la section (jobs connus, `every` de 1d à 90d) et avertit : jobs chiffrés, dont le test ne relira que
la structure ; plafond plus petit que le dernier résultat d'une préparation testée ; volume relu
sur 30 jours (`max_bytes` × tests sur 30 jours) au-delà du volume du bucket noté au dernier test,
au-delà duquel la sortie n'est plus gratuite chez Wasabi ; `sample_files: 0` avec des jobs de
fichiers testés, qui ne seront jamais relus (pour ne tester que les préparations, limiter
`verify.jobs` aux jobs de préparation).

**Planification.** Pas de tâche planifiée de plus : à la fin d'une sauvegarde planifiée réussie
(code 0 ou 1), complète et réelle, `run` lance le test si le dernier date de plus de `every` (à
2 h près, pour qu'il retombe le même jour de la semaine), dans le même processus et sous le même
verrou. Le bilan de la sauvegarde part d'abord, celui du test ensuite : un test en échec ne change
jamais le code de sortie ni le bilan de `run`. Une sauvegarde en erreur, partielle (`--job`) ou en
simulation ne lance jamais de test.

**Déroulé.**

1. Verrou de la sauvegarde (`run.lock`) : refusé (code 4) si une sauvegarde ou une restauration en
   place tourne ; une sauvegarde planifiée qui tombe pendant le test finit en « déjà en cours ».
   Quarantaine illisible : arrêt avant toute lecture du bucket (échec, code 3), comme `restore` ;
   la corriger, puis relancer le test.
2. Inventaire : pour chaque job, l'état le plus récent du bucket sous sa destination (comme
   `restore --list`, fichiers supprimés exclus) ; préfixes en quarantaine laissés de côté et signalés.
3. Échantillon : par job de fichiers, `sample_files` fichiers au hasard plus le plus récent ; par
   job qui envoie un résultat de préparation, tout le résultat. Les résultats de préparation passent
   d'abord sous le plafond `max_bytes` ; ce qui dépasse est « non testé, plafond atteint ».
4. Espace : volume de l'échantillon comparé à l'espace libre du disque des données, avec la réserve
   de 2 Go de la zone `staging` ; sinon arrêt avant toute lecture (échec, code 4, espace au bilan).
5. Téléchargement dans `<données>/verify/<run_id>/` (administrateurs seuls sous Windows ; compte de
   l'agent en 0700 ailleurs ; jamais un lien), 8 fichiers à la fois, par le code de `restore`
   (fichier temporaire, `os.Root`, aucun écrasement, fichiers réservés aux administrateurs).
6. Contrôles (tableau ci-dessous), puis fraîcheur des résultats de préparation.
7. Nettoyage : le dossier du test est effacé à la fin, réussi ou non, et au début de chaque test et
   de chaque `run` s'il en reste (arrêt brutal).

| Ce qui est relu | Contrôle |
| --- | --- |
| Tout fichier | taille égale à celle de la version ; MD5 comparé à l'ETag (MD5 des parties de 8 Mio pour un envoi en plusieurs parties) ; un ETag d'une autre forme : taille seule (`etag_unchecked`) |
| Fichier inchangé sur le poste depuis l'envoi (même taille, pas modifié après la version) | même empreinte que le fichier du poste (`source_ok`) ; un fichier modifié depuis n'est pas comparé (`source_changed`) ; même date et même taille mais contenu différent : avertissement (`source_different`) |
| Archive zip | chaque entrée relue, sommes CRC comparées, nombre d'entrées ; en plus `7z t` quand `tools.zip` est 7-Zip |
| Export PostgreSQL (`.dump`) | en-tête `PGDMP`, puis `pg_restore --list` (outil voisin de `tools.pg_dump`) ; `globals.sql` présent |
| Export MySQL, MariaDB (`.sql.gz`) | décompression complète (CRC gzip), dernière ligne `-- Dump completed` |
| Sauvegarde SQL Server (`.bak`, Windows) | `RESTORE VERIFYONLY … WITH CHECKSUM` par `tools.sqlcmd` ; le compte du service SQL Server reçoit le droit sur le seul dossier de la copie, retiré aussitôt après |
| Volume Docker (`.tar.gz`) | archive tar lue jusqu'au bout, nombre d'entrées |
| Chiffré gpg | paquets OpenPGP parcourus jusqu'à la fin : un paquet de chiffrement par clé déclarée, un seul paquet de données chiffrées, complet ; puis `gpg --list-packets` avec le trousseau des clés publiques déclarées (aucune autre clé) |
| Chiffré age | en-tête age valide, autant de destinataires que déclarés, taille cohérente avec les blocs de 64 Kio |

L'agent ne détient aucune clé privée de déchiffrement : un chiffré gpg ou age n'est contrôlé que dans sa structure
(« structure seule, contenu non relu », compté ok), jamais une relecture du contenu prétendue. Une
coupure à l'intérieur du dernier bloc d'un chiffré age ne se voit pas sans la clé : la taille et
l'empreinte comparées au bucket prouvent seulement que la copie est celle envoyée. Fraîcheur : la
version la plus récente d'un résultat de préparation doit dater d'après la dernière exécution
réussie de son job, moins 24 h ; sinon avertissement « résultat ancien ». Si `status.json` est
illisible, la fraîcheur ne se vérifie pas : chaque job de préparation finit partiel (« fraîcheur
non vérifiée »).

**Résultat.** **ok** : tout l'échantillon relu et contrôlé, au moins un fichier relu par job de
fichiers. **Partiel** : au moins un contrôle impossible (plafond atteint, outil absent, préfixe en
quarantaine, durée `timeout` atteinte), un job de fichiers dont aucun fichier n'a été relu
(`sample_files: 0`), un fichier différent de la source à date égale, un résultat ancien ou dont la
fraîcheur n'a pu être vérifiée, sans aucun échec. **Échec** : un fichier illisible, une empreinte
différente, un contrôle de préparation qui échoue, la quarantaine illisible, le bucket injoignable,
l'espace disque insuffisant. Un job ok dont aucun fichier relu n'a pu être contrôlé dans son contenu
(chiffrés gpg ou age en structure seule, ETag d'une autre forme en taille seule) porte la mention
« contenu non relu : structure ou taille seule » (`content_unchecked`, repris dans le certificat).

**Ce que le test prouve.** Que le bucket rend, pour l'échantillon, des versions complètes, lisibles
et conformes à ce qui a été envoyé (ETag, et fichier du poste quand il n'a pas changé). Il ne prouve
pas l'intégrité face à un bucket contrôlé par un tiers, qui servirait un contenu et un ETag
assortis, ni le contenu d'un chiffré, que l'agent ne peut pas déchiffrer.

Sur le poste : `verify.json` (dernier test, lu par `kura-agent status` : « Dernier test de
restauration : ok, 14/12 03:12, 1,8 Go relus en 4 min 10 s »), `verifications.jsonl` (une ligne par
test, 200 derniers, à part de `history.jsonl` ; `kura-agent history` en tire la ligne « Tests de
restauration »), et `logs/verify/<run_id>/verify.log` : une ligne par fichier relu (`OK`,
`DIFFÉRENT`, `ILLISIBLE`, `NON TESTÉ`, avec version, date et taille) et la sortie des outils de
contrôle. `run_id` d'un test : `verify-AAAA-MM-JJ_HHMM`. La fenêtre de détails de l'icône affiche
le dernier test et son résultat.

**Bilan.** Avec `verify.report` (recommandé), le test a son propre check healthchecks : `/start`,
puis succès pour un test ok, `/fail` pour un test partiel ou en échec (régler la période du check
sur `every`). Sans `verify.report`, un seul signal `/log` sur le check de la sauvegarde : il
s'inscrit au journal sans changer l'état du check, donc un échec n'alerte pas. Un test manuel
envoie son bilan comme un test planifié, sauf avec `--plan` ou `--job`. Corps du signal :

```text
kura-agent 0.26.0 sur SRV01
Test de restauration verify-2026-12-14_0312 : ok (code 0), 4 min 10 s, 1,8 Go relus à 7,4 Mo/s
Dernière sauvegarde réussie : il y a 4 h 40 min
job data : ok, 21 fichier(s), 412 Mo, 21 empreinte(s) identique(s), 9 identique(s) à la source
job compta : ok, 1 fichier(s), 52 Mo, chiffré age (structure seule, contenu non relu)
job gestion : ok, 1 fichier(s), 1,3 Go, contrôle sqlserver_bak ok
préparation gestion-db (db_export sqlserver) : ok, RESTORE VERIFYONLY
```

Webhook (`verify.report` ou `notify.report` de type webhook) : message `verify_finished`, même
transport et même signature HMAC que `run_finished`, schéma 1, sans file d'attente. Ni chemin ni
nom de fichier : des nombres, des identifiants de jobs et de préparations. `total_files` et
`total_bytes` (état du job dans le bucket) servent à estimer la durée d'une restauration complète.

```json
{
  "event": "verify_finished", "schema": 1, "host": "SRV01", "profile": "acme-srv01", "bucket": "acme-srv01",
  "run_id": "verify-2026-12-14_0312", "result": "ok", "exit_code": 0,
  "started_at": "2026-12-14T03:12:04+01:00", "ended_at": "2026-12-14T03:16:14+01:00", "duration_s": 250.2,
  "phases": { "list_s": 6.1, "download_s": 221.7, "checks_s": 22.4 },
  "bytes": 1932735283, "files": 22, "throughput_bps": 8718000, "max_bytes": 5368709120,
  "last_success": "2026-12-13T22:31:40+01:00", "last_success_age_s": 16824,
  "jobs": [
    { "id": "data", "result": "ok", "files": 21, "bytes": 432013312, "sampled": 21, "sampled_bytes": 432013312,
      "total_files": 48210, "total_bytes": 96120000000, "etag_ok": 21, "source_ok": 9, "source_changed": 12 },
    { "id": "compta", "result": "ok", "files": 1, "bytes": 52428800, "sampled": 1, "sampled_bytes": 52428800,
      "total_files": 1, "total_bytes": 52428800, "etag_ok": 1, "source_ok": 0, "prepare": "compta-chiffre",
      "checks": [{ "type": "age", "result": "structure_only", "files": 1 }],
      "newest_version": "2026-12-13T22:20:11Z" }
  ],
  "prepares": [
    { "id": "compta-chiffre", "type": "age", "input": "compta-zip", "result": "ok", "check": "structure_only", "files": 1 }
  ],
  "tools": { "agent": "0.26.0", "aws_cli": "2.27.3" },
  "config_sha256": "…", "agent_version": "0.26.0", "sent_at": "2026-12-14T02:16:15Z"
}
```

Avec un certificat de PRA, le message porte aussi `certificate` : numéro, empreinte (`sha256`),
empreinte de la clé (`key`), nom du fichier et, dans `signed`, le certificat signé entier, pour un
traitement automatique ; un certificat refusé donne `certificate_error`. `verify.json` et
`verifications.jsonl` gardent la même rubrique sans `signed`.

Codes de sortie de `verify` :

| Code | Signification |
| --- | --- |
| 0 | Test réussi |
| 1 | Test partiel (contrôle impossible, plafond atteint, aucun fichier relu pour un job, résultat ancien) |
| 2 | Test en échec (fichier illisible, empreinte différente, contrôle de préparation en échec) |
| 3 | Configuration invalide, outil introuvable, clé absente, quarantaine illisible |
| 4 | Refusé : sauvegarde ou restauration en cours, droits, espace disque |
| 5 | Bucket injoignable ou clé refusée |
| 6 | Annulé |
| 7 | Test réussi ou partiel, certificat de PRA demandé mais refusé (clé de signature absente ou illisible, écriture impossible) |

Constantes dans `internal/verify`.

### Certificat de PRA : `kura-agent certificate`

Un certificat de PRA (EVO-22) prouve à un client, un auditeur ou un assureur qu'une restauration a
réellement été testée sur le poste, et en donne les résultats mesurés. Il est produit à la fin d'un
test **complet** réussi ou partiel (pas avec `--job` ni `--plan`) : avec `verify --certificate`, ou
pour chaque test planifié avec `verify.certificate: true`. Un test en échec ou annulé n'en donne
aucun, seulement son bilan.

```sh
kura-agent verify --certificate                 # test, puis certificat s'il est réussi ou partiel
kura-agent certificate --last                   # certificat produit à la fin du dernier test, sans refaire le test
kura-agent certificate --last --json            # le certificat signé, tel quel
kura-agent certificate --list                   # certificats gardés sur le poste
kura-agent certificate --public-key             # clé publique (base64) et empreinte, à comparer à la console
kura-agent certificate --verify FICHIER         # contrôle de la signature avec la clé du poste
kura-agent certificate --verify FICHIER --key CLÉ   # avec une clé publique donnée, sans droits ni coffre
```

**Clé de signature.** Une paire Ed25519 par poste, créée par la console et remise par le paquet
`.kura` (installation complète, ou « clé de signature seule » pour un poste déjà installé,
`kura-agent import`). La clé privée vit dans le coffre comme les autres secrets, sous le nom
`pra-signing` (DPAPI, systemd-creds, trousseau) ; elle n'est jamais écrite en clair, ni dans un
journal, ni dans le certificat. La console ne garde que la clé publique. Sans clé, `verify
--certificate` fait le test mais refuse le certificat (code 7) et le dit dans le bilan ; `validate`
avertit quand `verify.certificate` est demandé sans clé dans le coffre.

**Contenu** (`payload`, format `pkg/pra`) : numéro `<poste>-AAAAMMJJ-HHMM`, date d'émission,
`run_id` du test et son résultat (`ok` ou `partial`) ; poste (nom, système, architecture),
`profile.name` et bucket ; périmètre (jobs testés avec source et destination, préparations, jobs
hors de `verify.jobs`) ; **RPO constaté** : âge de la dernière sauvegarde réussie au moment du test,
plus grand écart entre deux sauvegardes réussies et taux de réussite sur les 30 jours d'avant le
test, par le calcul de `kura-agent history` (période raccourcie pour un poste récent, rien
d'inventé sans historique) ; **RTO mesuré** : durée réelle du test, volume et fichiers relus,
débit, et le temps estimé pour tout restaurer (volume des jobs testés dans le bucket au débit
mesuré), toujours marqué comme estimation ; vérifications par job et par préparation (comptes,
contrôles, résultats) ; versions de l'agent, de la CLI AWS et des outils des préparations,
empreinte SHA-256 de la configuration. Ni chemin ni nom de fichier restauré, ni message d'outil,
ni secret. Le client n'y figure pas : l'agent ne le connaît pas, la console l'ajoute.

**Format** : `{"format":"kura-pra","v":1,"alg":"ed25519","key":"SHA256:…","payload":"<base64>",
"sig":"<base64>"}`. La signature porte sur les octets exacts de `payload` ; `key` est l'empreinte de
la clé publique (SHA-256 en base64, comme `ssh-keygen -l`) ; l'empreinte du certificat est le
SHA-256 de `payload`. Fichier `pra-<numéro>.kura-pra.json` dans `<données>/certificates/`
(administrateurs et agent seulement), jamais écrasé ; les 24 derniers sont gardés. Les certificats
ne vont jamais dans le bucket : la console ne les y lirait pas, et un attaquant sur le poste
pourrait les y remplacer ; ils se remettent à la console par import.

**Ce que prouve la signature** : qu'un test a tourné sur une machine qui détient la clé du poste.
Le certificat n'est signé qu'à la fin du test, par le processus qui l'a mené : `certificate --last`
ressort celui qui a été gardé et n'en produit jamais après coup depuis `verify.json`. La signature
ne protège pas contre un administrateur du poste qui voudrait tricher (binaire modifié lancé avec
la vraie clé) ; la version de l'agent et l'empreinte de la configuration y figurent pour cela.

Codes de sortie de `certificate` : 0 ok · 2 signature invalide ou fichier illisible (`--verify`) ·
3 aucun certificat (aucun test, test sans certificat demandé, en échec ou limité à certains jobs) · 4 refusé
(options, droits) · 7 clé de signature absente ou illisible.

## Codes de sortie de `run`

| Code | Signification |
| --- | --- |
| 0 | Tous les jobs OK |
| 1 | Avertissement (fichiers ignorés car verrouillés, job sauté car Outlook ouvert, fichier verrouillé toléré sans copie ou en retard, job pas dû mais pas à jour) |
| 2 | Au moins un job en erreur |
| 3 | Configuration invalide ou AWS CLI introuvable |
| 4 | Une exécution est déjà en cours |
| 5 | Au moins un job bloqué par le garde-fou |
| 6 | Annulée |

Un job pas dû (`not_due`) ne change pas le code de sortie, sauf s'il n'est pas à jour (dernier
passage en échec, ou en retard) : l'exécution finit alors en avertissement (code 1).

Un fichier que la CLI signale (« Skipping file … ») alors qu'une exclusion du job l'écarte de
toute façon ne compte pas : la CLI vérifie l'existence des fichiers avant d'appliquer
`--exclude`, si bien qu'un lien symbolique cassé dans un dossier exclu (`.venv` créé sous WSL,
par exemple) la fait sortir en code 2 à chaque passage. L'agent rejoue le filtrage de la CLI
sur le chemin signalé ; seuls les fichiers réellement manqués donnent un avertissement.

## Fichiers sur la machine

```text
C:\ProgramData\Kura\
├── config.yaml
├── status.json              état courant, réécrit atomiquement
├── history.jsonl            une ligne par exécution (logging.history_days, 365 jours par défaut)
├── suspend.json             suspension en cours (kura-agent suspend)
├── suspensions.jsonl        suspensions et reprises (1 000 dernières), lues par kura-agent history
├── restore.json             dernière restauration (kura-agent status)
├── verify.json              dernier test de restauration (kura-agent verify, status, icône)
├── verifications.jsonl      une ligne par test de restauration (200 derniers)
├── verify\                  copies d'un test de restauration le temps du test, effacées à la fin (administrateurs)
├── certificates\            certificats de PRA signés, pra-<poste>-AAAAMMJJ-HHMM.kura-pra.json (24 derniers, administrateurs)
├── update.json              version disponible, canal de la recherche, dernière mise à jour (self-update, status, icône)
├── locked.json              fichiers verrouillés tolérés (locked_files), suivis jusqu'à leur envoi
├── docker-paused.json       conteneurs gelés par la préparation en cours (Linux, docker_volume)
├── credentials\             secrets chiffrés (administrateurs seulement)
├── staging\                 préparations (archives) le temps d'une exécution, vidée à la fin
├── edit\                    éditeur de configuration : verrou, texte vérifié avant installation (administrateurs)
├── config.yaml.<date>.bak   versions précédentes de la configuration (20 au plus)
├── config.known.yaml        dernière configuration installée ou vue par une exécution (repérage d'une modification hors de Kura)
├── pending\                 bilans webhook en attente de renvoi
└── logs\
    ├── config-changes.log   modifications de la configuration (config apply, éditeur de l'icône)
    ├── restore-20261028-111203.log   une restauration, une ligne par fichier
    ├── verify\verify-2026-12-14_0312\verify.log   un test de restauration, une ligne par fichier relu
    └── runs\2026-10-24_2230\
        ├── run.log          déroulé de l'exécution
        ├── data.log         commandes et sortie brute d'aws pour le job "data"
        ├── prepare-courrier.log   sortie de l'outil zip de la préparation "courrier"
        └── outlook.log
```

`KURA_DATA_DIR` remplace `C:\ProgramData\Kura` (tests, développement).

Sous Linux, `/var/lib/kura` et `/var/log/kura` appartiennent au compte du service, alors que des
commandes lancées en root (`install`, `config apply`, `verify`, `suspend`, `self-update`) y
écrivent. Aucune de ces écritures ne suit un lien (`internal/safefile`) : chaque dossier sous le
plus proche parent de confiance est ouvert sans suivre de lien, un fichier est écrit par un
temporaire au nom aléatoire créé en exclusif puis renommé, et un ajout en fin de journal refuse un
lien, un fichier d'un autre compte ou à plusieurs liens physiques. Le dossier `edit` et celui du
coffre refusent un lien et un autre propriétaire. Sous macOS, un outil de préparation qui porte une
ACL étendue (ou dont l'ACL ne peut être lue) est refusé.

## Organisation du code

```text
cmd/kura-agent/     ligne de commande (kura-agent.exe, et kura-agentw.exe compilé avec -H=windowsgui)
pkg/config/         format de configuration (importé par kura-ctl)
pkg/pack/           paquet .kura chiffré remis par kura-ctl (scellé par kura-ctl, ouvert par import et install), clé de signature Ed25519
pkg/pra/            certificat de PRA kura-pra v1 : contenu, signature Ed25519, vérification (importé par kura-ctl)
internal/runner/    orchestration d'une exécution, jobs dus ou non (every, days), codes de sortie
internal/awscli/    commandes aws s3 sync, lecture de leur sortie
internal/guard/     comptage des sources, seuils du garde-fou
internal/procs/     recherche et arrêt de processus toutes sessions
internal/execx/     lancement d'aws.exe sans fenêtre, arrêt garanti
internal/lock/      verrou d'exécution (run.lock)
internal/machine/   système de la machine pour le bilan (registre, os-release, sw_vers), un fichier par système
internal/diskfree/  espace libre et taille d'un volume, racine ou point de montage
internal/power/     mise en veille automatique bloquée pendant run (Windows), veilles repérées pendant une exécution
internal/state/     status.json, history.jsonl, locked.json, suspend.json et suspensions.jsonl
internal/history/   bilan d'une période tiré de history.jsonl : prévues et manquées, taux, trous, durées, jobs, préparations ; texte (text.go) partagé par kura-agent history et l'icône
internal/report/    bilan vers healthchecks (texte, text.go) ou webhook (JSON, schéma 5), file d'attente pending ; signaux de désactivation (protection.go, protection_changed)
internal/ipc/       dialogue run ↔ icône : messages JSON, canal nommé par session
internal/tray/      icône : modèle d'affichage (portable), interface Win32, fenêtre de détails et son onglet « 30 derniers jours » (details.go portable), éditeur de configuration
internal/confedit/  modification de la configuration : différences, secrets en clair, copies .bak, champs changés, affaiblissements de la protection (weaken.go)
internal/creds/     coffre de secrets (DPAPI sous Windows, systemd-creds sous Linux, trousseau sous macOS)
internal/platform/  fonctions dépendantes du système : ce qui est écrit pour chacun, « non pris en charge »
internal/systemd/   planification Linux : kura-sync.service et kura-sync.timer, secrets du service (ImportCredential ou, avant systemd 254, LoadCredentialEncrypted), systemctl
internal/setup/     ACL, copie des fichiers, icône au démarrage, ancien compte svc-kura (install)
internal/awsinstall/ CLI AWS absente : MSI fourni ou téléchargé, signature Amazon vérifiée, msiexec
internal/schedtask/ tâches \Kura\Sync et \Kura\Restore : XML du Planificateur, schtasks
internal/paths/     emplacements sur disque
internal/safefile/  écritures dans les dossiers de l'agent sans jamais suivre un lien (temporaire exclusif renommé, ajout refusé sur un lien ou le fichier d'un autre compte)
internal/secdir/    dossiers réservés : ACL et refus des points de reparse (Windows), refus d'un lien et d'un autre propriétaire (Linux, macOS)
internal/selfupdate/ nouvelles versions : releases GitHub, canal du poste, attestation de release vérifiée (sigstore-go)
internal/prepare/   préparations : outils vérifiés (droits, version), zone de préparation, archive zip, exports, volumes Docker, archive du système (system.go, tar_unix.go), manifeste des droits (rights_unix.go), chiffrement
internal/restore/   restauration : chemin → clé, versions du bucket (SDK AWS), état à une date, écriture confinée
internal/sysrestore/ restore --system (Linux) : extraction de l'archive du système, propriétaires par nom, manifeste des droits
internal/verify/    test de restauration : inventaire, échantillon, téléchargement, ETag, source, contrôles des préparations, verify.json
internal/vss/       clichés VSS (Windows) : API vssapi.dll sans writers, volumes, writers, espace des clichés ; correspondance des chemins (portable)
internal/fakes3/    faux bucket S3 en mémoire pour les essais de la vraie CLI AWS (tests seulement)
internal/certificate/ certificat de PRA d'un test : RPO (internal/history), RTO, périmètre, signature, dossier certificates (24 derniers)
```

`internal/runner` ne dépend d'aucune interface graphique : ses tests utilisent une fausse CLI AWS
et un faux gestionnaire de processus (nuit normale, garde-fou, `--force-deletes`, fichiers verrouillés,
erreurs passagères et définitives, Outlook impossible à fermer, source absente, simulation, annulation).
