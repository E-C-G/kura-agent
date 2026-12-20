package verify

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Contrôles faits par l'agent lui-même, sans outil : chacun lit la copie téléchargée
// jusqu'au bout. Un fichier tronqué ou altéré les fait échouer.

// checkZip relit chaque entrée de l'archive : archive/zip compare la somme CRC de chaque
// entrée à la fin de sa lecture. Renvoie le nombre d'entrées.
func checkZip(r io.ReaderAt, size int64) (int, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return 0, fmt.Errorf("archive zip illisible : %w", err)
	}
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return 0, fmt.Errorf("entrée %d illisible : %w", len(z.File), err)
		}
		_, err = io.Copy(io.Discard, rc)
		rc.Close()
		if err != nil {
			return 0, fmt.Errorf("entrée illisible ou somme CRC différente : %w", err)
		}
	}
	return len(z.File), nil
}

// pgdmpMagic : en-tête d'un export pg_dump au format custom.
const pgdmpMagic = "PGDMP"

// checkPGDumpHeader : l'export commence par PGDMP.
func checkPGDumpHeader(r io.Reader) error {
	var b [5]byte
	if _, err := io.ReadFull(r, b[:]); err != nil || string(b[:]) != pgdmpMagic {
		return errors.New("en-tête PGDMP absent : pas un export pg_dump au format custom")
	}
	return nil
}

// checkSQLGz décompresse l'export jusqu'au bout (gzip contrôle sa somme CRC et sa
// taille) et vérifie sa dernière ligne : « -- Dump completed », écrite par mysqldump et
// mariadb-dump à la toute fin.
func checkSQLGz(r io.Reader) error {
	z, err := gzip.NewReader(bufio.NewReader(r))
	if err != nil {
		return fmt.Errorf("export gzip illisible : %w", err)
	}
	defer z.Close()
	t := &tail{}
	if _, err := io.Copy(t, z); err != nil {
		return fmt.Errorf("décompression interrompue (fichier tronqué ou altéré) : %w", err)
	}
	if last := t.lastLine(); !strings.HasPrefix(last, "-- Dump completed") {
		return errors.New("export incomplet : dernière ligne autre que « -- Dump completed »")
	}
	return nil
}

// tail garde la fin d'un flux, pour en lire la dernière ligne.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	const keep = 4096
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*keep {
		t.buf = append([]byte(nil), t.buf[len(t.buf)-keep:]...)
	}
	return len(p), nil
}

func (t *tail) lastLine() string {
	s := strings.TrimRight(string(t.buf), "\r\n \t")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// checkTarGz lit l'archive d'un volume Docker jusqu'au bout ; renvoie le nombre
// d'entrées (fichiers, dossiers et liens).
func checkTarGz(r io.Reader) (int, error) {
	z, err := gzip.NewReader(bufio.NewReader(r))
	if err != nil {
		return 0, fmt.Errorf("archive gzip illisible : %w", err)
	}
	defer z.Close()
	tr := tar.NewReader(z)
	n := 0
	for {
		_, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return n, fmt.Errorf("archive tar illisible après %d entrée(s) : %w", n, err)
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return n, fmt.Errorf("archive tar tronquée après %d entrée(s) : %w", n, err)
		}
		n++
	}
	// Fin de l'archive : le reste du flux gzip est lu pour contrôler sa somme.
	if _, err := io.Copy(io.Discard, z); err != nil {
		return n, fmt.Errorf("archive gzip tronquée ou altérée : %w", err)
	}
	if n == 0 {
		return 0, errors.New("archive vide")
	}
	return n, nil
}

// Format age (age-encryption.org/v1) : en-tête texte (une strophe « -> » par
// destinataire, puis « --- » et le MAC), nonce de 16 octets, puis blocs de 64 Kio de
// clair suivis chacun de 16 octets d'authentification ; le dernier bloc est plus court,
// et vide seulement si le clair l'est.
const (
	ageIntro     = "age-encryption.org/v1\n"
	ageNonce     = 16
	ageChunk     = 64 << 10
	ageTag       = 16
	ageMaxHeader = 64 << 10
)

// checkAge contrôle la structure d'un chiffré age : en-tête valide, recipients strophes
// (une par destinataire déclaré), taille cohérente avec le découpage en blocs. Le
// contenu n'est pas déchiffré (aucune clé privée sur le poste).
func checkAge(r io.Reader, size int64, recipients int) error {
	br := bufio.NewReaderSize(r, 4096)
	var header int64
	readLine := func() (string, error) {
		line, err := br.ReadString('\n')
		header += int64(len(line))
		if err != nil {
			return "", errors.New("en-tête age incomplet")
		}
		if header > ageMaxHeader {
			return "", errors.New("en-tête age trop long")
		}
		return line, nil
	}
	intro, err := readLine()
	if err != nil || intro != ageIntro {
		return errors.New("en-tête age absent : pas un fichier age-encryption.org/v1")
	}
	stanzas := 0
	inBody := false
	for {
		line, err := readLine()
		if err != nil {
			return err
		}
		switch {
		case strings.HasPrefix(line, "-> "):
			stanzas++
			inBody = true
		case strings.HasPrefix(line, "---"):
			if !strings.HasPrefix(line, "--- ") || len(strings.TrimSpace(line[4:])) != 43 {
				return errors.New("MAC de l'en-tête age illisible")
			}
			goto payload
		case inBody:
			if len(strings.TrimRight(line, "\n")) > 64 {
				return errors.New("strophe age illisible")
			}
		default:
			return errors.New("en-tête age illisible")
		}
	}
payload:
	if stanzas != recipients {
		return fmt.Errorf("%d destinataire(s) dans l'en-tête, %d déclaré(s)", stanzas, recipients)
	}
	body := size - header
	if body < ageNonce+ageTag {
		return errors.New("chiffré age tronqué : aucun bloc après l'en-tête")
	}
	l := body - ageNonce
	full, rest := l/(ageChunk+ageTag), l%(ageChunk+ageTag)
	switch {
	case rest == 0: // dernier bloc plein
	case rest < ageTag, rest == ageTag && full > 0:
		return errors.New("chiffré age tronqué : taille incohérente avec les blocs de 64 Kio")
	}
	// La taille annoncée est bien celle lue : le reste du fichier est parcouru.
	n, err := io.Copy(io.Discard, br)
	if err != nil {
		return fmt.Errorf("lecture du chiffré age : %w", err)
	}
	if n != body {
		return errors.New("chiffré age tronqué")
	}
	return nil
}

// OpenPGP (RFC 4880, RFC 9580) : paquets successifs. Un chiffré gpg porte un paquet de
// clé de session chiffrée (étiquette 1) par destinataire, puis un paquet de données
// chiffrées (18, ou 20 en AEAD) qui va jusqu'à la fin du fichier.
const (
	pgpPKESK = 1
	pgpSEIPD = 18
	pgpAEAD  = 20
	pgpSED   = 9 // ancien format sans intégrité : refusé
)

// checkGPGPackets parcourt les paquets jusqu'à la fin du fichier : recipients paquets
// de clé de session, puis un seul paquet de données chiffrées, complet. Le contenu
// n'est pas déchiffré.
func checkGPGPackets(r io.Reader, recipients int) error {
	br := bufio.NewReader(r)
	pkesk, data := 0, 0
	for {
		tag, err := pgpPacket(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("chiffré gpg tronqué ou illisible : %w", err)
		}
		switch tag {
		case pgpPKESK:
			if data > 0 {
				return errors.New("paquet de clé après les données chiffrées")
			}
			pkesk++
		case pgpSEIPD, pgpAEAD:
			data++
		case pgpSED:
			return errors.New("données chiffrées sans contrôle d'intégrité (ancien format)")
		default:
			return fmt.Errorf("paquet OpenPGP inattendu (étiquette %d)", tag)
		}
	}
	switch {
	case data != 1:
		return fmt.Errorf("%d paquet(s) de données chiffrées, 1 attendu", data)
	case pkesk != recipients:
		return fmt.Errorf("%d paquet(s) de chiffrement, %d clé(s) déclarée(s)", pkesk, recipients)
	}
	return nil
}

// pgpPacket lit un paquet entier (en-tête et corps) et renvoie son étiquette ; io.EOF
// propre entre deux paquets.
func pgpPacket(r *bufio.Reader) (int, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, io.EOF
	}
	if b&0x80 == 0 {
		return 0, errors.New("en-tête de paquet invalide")
	}
	skip := func(n int64) error {
		got, err := io.CopyN(io.Discard, r, n)
		if err != nil || got != n {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	if b&0x40 == 0 { // ancien format
		tag := int(b>>2) & 0x0f
		var n int64
		switch b & 3 {
		case 0, 1, 2:
			size := []int{1, 2, 4}[b&3]
			buf := make([]byte, size)
			if _, err := io.ReadFull(r, buf); err != nil {
				return 0, io.ErrUnexpectedEOF
			}
			for _, c := range buf {
				n = n<<8 | int64(c)
			}
		case 3: // longueur indéterminée : jusqu'à la fin
			if _, err := io.Copy(io.Discard, r); err != nil {
				return 0, err
			}
			return tag, nil
		}
		return tag, skip(n)
	}
	tag := int(b & 0x3f)
	for {
		n, partial, err := pgpNewLength(r)
		if err != nil {
			return 0, err
		}
		if err := skip(n); err != nil {
			return 0, err
		}
		if !partial {
			return tag, nil
		}
	}
}

// pgpNewLength lit une longueur au nouveau format ; partial : un autre morceau suit.
func pgpNewLength(r *bufio.Reader) (n int64, partial bool, err error) {
	c, err := r.ReadByte()
	if err != nil {
		return 0, false, io.ErrUnexpectedEOF
	}
	switch {
	case c < 192:
		return int64(c), false, nil
	case c < 224:
		d, err := r.ReadByte()
		if err != nil {
			return 0, false, io.ErrUnexpectedEOF
		}
		return (int64(c)-192)<<8 + int64(d) + 192, false, nil
	case c < 255:
		return 1 << (c & 0x1f), true, nil
	}
	var buf [4]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return 0, false, io.ErrUnexpectedEOF
	}
	return int64(buf[0])<<24 | int64(buf[1])<<16 | int64(buf[2])<<8 | int64(buf[3]), false, nil
}
