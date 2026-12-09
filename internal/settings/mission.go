package settings

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/acl"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/cli"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/depot"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/gamecfg"
	"github.com/OrdepRoinuj/Projeto-Gerenciador-Dayz/internal/store/dbq"
)

// MissionInfo descreve uma pasta elegivel descoberta em <instance_root>/server/mpmissions/.
type MissionInfo struct {
	Name           string `json:"name"`
	HasInit        bool   `json:"has_init"`
	HasEconomyCore bool   `json:"has_economy_core"`
	HasTypes       bool   `json:"has_types"`
	HasStorage     bool   `json:"has_storage"`
}

// MissionsView e a visao somente leitura das missoes disponiveis para uma instancia.
type MissionsView struct {
	Current         string        `json:"current"`
	PendingMission  string        `json:"pending_mission,omitempty"`
	HasContentDraft bool          `json:"has_content_draft"`
	Missions        []MissionInfo `json:"missions"`
}

// MissionResult descreve o resultado da operacao exclusiva SetMission.
type MissionResult struct {
	Rev             int64  `json:"rev"`
	Changed         bool   `json:"changed"`
	PreviousMission string `json:"previous_mission"`
	Mission         string `json:"mission"`
	PendingRestart  bool   `json:"pending_restart"`
}

// ListMissions lista somente leitura os subdiretorios reais diretamente dentro de
// <instance_root>/server/mpmissions/, ignorando arquivos soltos e links que escapem da raiz.
func (s *Service) ListMissions(ctx context.Context, instanceID string) (MissionsView, error) {
	inst, err := s.Store.R.GetInstance(ctx, instanceID)
	if err != nil {
		return MissionsView{}, usage("instancia %s nao existe", instanceID)
	}
	hasDraft, err := hasPendingContent(ctx, s.Store.R, instanceID)
	if err != nil {
		return MissionsView{}, err
	}
	out := MissionsView{
		Current:         inst.MissionFolder,
		PendingMission:  inst.PendingMissionFolder,
		HasContentDraft: hasDraft,
		Missions:        []MissionInfo{},
	}

	mpDir := filepath.Join(inst.RootPath, "server", "mpmissions")
	st, err := os.Stat(mpDir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return MissionsView{}, fmt.Errorf("settings: lendo mpmissions de %s: %w", instanceID, err)
	}
	if !st.IsDir() {
		return out, nil
	}

	realRoot, err := evalRealPath(mpDir)
	if err != nil {
		return MissionsView{}, fmt.Errorf("settings: resolvendo mpmissions de %s: %w", instanceID, err)
	}

	entries, err := os.ReadDir(mpDir)
	if err != nil {
		return MissionsView{}, fmt.Errorf("settings: listando mpmissions de %s: %w", instanceID, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		realDir, err := resolveMissionDir(mpDir, realRoot, name)
		if err != nil {
			continue
		}
		out.Missions = append(out.Missions, MissionInfo{
			Name:           name,
			HasInit:        isRegularFile(filepath.Join(realDir, "init.c")),
			HasEconomyCore: isRegularFile(filepath.Join(realDir, "cfgeconomycore.xml")),
			HasTypes:       isRegularFile(filepath.Join(realDir, "db", "types.xml")),
			HasStorage:     isDirectory(filepath.Join(realDir, "storage_1")),
		})
	}
	slices.SortFunc(out.Missions, func(a, b MissionInfo) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out, nil
}

func isStoppedStatus(status string) bool {
	return status == "stopped" || status == "crashed" || status == "crash_loop"
}

func (s *Service) currentRev(ctx context.Context, instanceID string) (int64, error) {
	nextRev, err := s.Store.R.NextRevision(ctx, instanceID)
	if err != nil {
		return 0, err
	}
	if nextRev <= 1 {
		return 0, nil
	}
	return nextRev - 1, nil
}

// SetMission altera exclusivamente o diretorio da missao ativa de uma instancia, sem modificar
// outros parametros nem tocar nos arquivos de mpmissions/ ou no processo do servidor.
//
// C4:
//   - Instancia rodando: grava apenas pending_mission_folder + config_pending_restart = 1 no banco,
//     sem alterar mission_folder nem serverDZ.cfg (a promocao acontece no proximo prepare/boot).
//   - Instancia parada: envolve em Sup.WithStopped e grava serverDZ.cfg atomicamente fora do InTx.
func (s *Service) SetMission(ctx context.Context, instanceID, missionName, actor string) (MissionResult, error) {
	unlock, ok := s.Store.InstanceLocks().TryLockExclusive(instanceID)
	if !ok {
		return MissionResult{}, cli.Codef(cli.ExitConflict,
			"outra operacao de configuracao ou conteudo esta em andamento na instancia %s; tente novamente", instanceID)
	}
	defer unlock()

	if err := validateMissionName(missionName); err != nil {
		return MissionResult{}, err
	}
	inst, err := s.Store.R.GetInstance(ctx, instanceID)
	if err != nil {
		return MissionResult{}, usage("instancia %s nao existe", instanceID)
	}

	mpDir := filepath.Join(inst.RootPath, "server", "mpmissions")
	realRoot, err := evalRealPath(mpDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return MissionResult{}, usage("pasta mpmissions nao existe para a instancia %s", instanceID)
		}
		return MissionResult{}, fmt.Errorf("settings: resolvendo mpmissions de %s: %w", instanceID, err)
	}
	if _, err := resolveMissionDir(mpDir, realRoot, missionName); err != nil {
		return MissionResult{}, err
	}

	if err := checkNoPendingContent(ctx, s.Store.R, instanceID); err != nil {
		return MissionResult{}, err
	}

	if !isStoppedStatus(inst.Status) {
		return s.setMissionRunning(ctx, inst, missionName, actor)
	}

	var result MissionResult
	var startedConcurrently bool
	runStopped := func(lockedInst dbq.Instance) error {
		if !isStoppedStatus(lockedInst.Status) {
			startedConcurrently = true
			inst = lockedInst
			return nil
		}
		var err error
		result, err = s.setMissionStoppedLocked(ctx, lockedInst, missionName, actor)
		return err
	}

	if s.Sup != nil {
		err = s.Sup.WithStopped(ctx, instanceID, runStopped)
		if err != nil && cli.Code(err) == cli.ExitPrecondition {
			// A instancia subiu concorrentemente entre a leitura inicial e WithStopped: trata como rodando.
			fresh, gerr := s.Store.R.GetInstance(ctx, instanceID)
			if gerr == nil && !isStoppedStatus(fresh.Status) {
				return s.setMissionRunning(ctx, fresh, missionName, actor)
			}
			return MissionResult{}, err
		}
		if err != nil {
			return MissionResult{}, err
		}
		if startedConcurrently {
			return s.setMissionRunning(ctx, inst, missionName, actor)
		}
		return result, nil
	}

	if err := runStopped(inst); err != nil {
		return MissionResult{}, err
	}
	if startedConcurrently {
		return s.setMissionRunning(ctx, inst, missionName, actor)
	}
	return result, nil
}

// setMissionRunning grava apenas pending_mission_folder + config_pending_restart = 1 no banco,
// mantendo mission_folder em uso e sem escrever serverDZ.cfg ate o proximo boot (C4).
func (s *Service) setMissionRunning(ctx context.Context, inst dbq.Instance, missionName, actor string) (MissionResult, error) {
	effective := inst.PendingMissionFolder
	if effective == "" {
		effective = inst.MissionFolder
	}
	if missionName == effective {
		curRev, err := s.currentRev(ctx, inst.ID)
		if err != nil {
			return MissionResult{}, err
		}
		return MissionResult{
			Rev:             curRev,
			Changed:         false,
			PreviousMission: inst.MissionFolder,
			Mission:         effective,
			PendingRestart:  inst.ConfigPendingRestart == 1 || inst.PendingMissionFolder != "",
		}, nil
	}

	if s.beforeWrite != nil {
		s.beforeWrite(inst.ID)
	}

	pendingVal := missionName
	if missionName == inst.MissionFolder {
		pendingVal = ""
	}
	now := s.now().UnixMilli()
	var rev int64
	err := s.Store.InTx(ctx, func(q *dbq.Queries) error {
		if err := checkNoPendingContent(ctx, q, inst.ID); err != nil {
			return err
		}
		if err := q.SetPendingMissionFolder(ctx, dbq.SetPendingMissionFolderParams{
			PendingMissionFolder: pendingVal,
			UpdatedAt:            now,
			ID:                   inst.ID,
		}); err != nil {
			return err
		}
		var recErr error
		rev, _, recErr = s.record(ctx, q, inst.ID, fmt.Sprintf("missao alterada: %s -> %s", inst.MissionFolder, missionName), actor, nil)
		return recErr
	})
	if err != nil {
		return MissionResult{}, err
	}
	return MissionResult{
		Rev:             rev,
		Changed:         true,
		PreviousMission: inst.MissionFolder,
		Mission:         missionName,
		PendingRestart:  true,
	}, nil
}

// setMissionStoppedLocked aplica a troca imediatamente sob Sup.WithStopped, gravando serverDZ.cfg
// atomicamente fora da transacao SQLite (InTx) para nao segurar o lock de escrita durante I/O (C4).
func (s *Service) setMissionStoppedLocked(ctx context.Context, inst dbq.Instance, missionName, actor string) (MissionResult, error) {
	if missionName == inst.MissionFolder && inst.PendingMissionFolder == "" {
		curRev, err := s.currentRev(ctx, inst.ID)
		if err != nil {
			return MissionResult{}, err
		}
		return MissionResult{
			Rev:             curRev,
			Changed:         false,
			PreviousMission: inst.MissionFolder,
			Mission:         inst.MissionFolder,
			PendingRestart:  inst.ConfigPendingRestart == 1,
		}, nil
	}

	if s.beforeWrite != nil {
		s.beforeWrite(inst.ID)
	}

	cfgPath := filepath.Join(inst.RootPath, "configs", "serverDZ.cfg")
	existingCfg, err := os.ReadFile(cfgPath)
	existedCfg := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return MissionResult{}, fmt.Errorf("settings: lendo %s: %w", cfgPath, err)
	}

	var newCfg []byte
	if existedCfg {
		newCfg = patchServerDZTemplate(existingCfg, missionName)
	} else {
		newCfg, err = s.renderServerDZForMission(ctx, inst, missionName)
		if err != nil {
			return MissionResult{}, err
		}
	}

	cfgDir := filepath.Dir(cfgPath)
	createdDir := false
	if _, statErr := os.Stat(cfgDir); errors.Is(statErr, fs.ErrNotExist) {
		if err := os.MkdirAll(cfgDir, 0o750); err != nil {
			return MissionResult{}, fmt.Errorf("settings: criando %s: %w", cfgDir, err)
		}
		createdDir = true
	}
	if createdDir {
		if err := acl.Restrict(cfgDir); err != nil {
			return MissionResult{}, err
		}
	}

	// C4: escrita atomica em disco acontece FORA de s.Store.InTx.
	if err := writeFileAtomic(cfgPath, newCfg); err != nil {
		return MissionResult{}, fmt.Errorf("settings: gravando serverDZ.cfg atomicamente: %w", err)
	}

	prevMission := inst.MissionFolder
	now := s.now().UnixMilli()
	var rev int64
	err = s.Store.InTx(ctx, func(q *dbq.Queries) error {
		if err := checkNoPendingContent(ctx, q, inst.ID); err != nil {
			return err
		}
		if err := q.UpdateInstanceMissionFolder(ctx, dbq.UpdateInstanceMissionFolderParams{
			MissionFolder: missionName,
			UpdatedAt:     now,
			ID:            inst.ID,
		}); err != nil {
			return err
		}
		if err := q.MarkConfigPending(ctx, dbq.MarkConfigPendingParams{
			UpdatedAt: now,
			ID:        inst.ID,
		}); err != nil {
			return err
		}
		var recErr error
		rev, _, recErr = s.record(ctx, q, inst.ID, fmt.Sprintf("missao alterada: %s -> %s", prevMission, missionName), actor, nil)
		return recErr
	})
	if err != nil {
		if existedCfg {
			_ = writeFileAtomic(cfgPath, existingCfg)
		} else {
			_ = os.Remove(cfgPath)
		}
		return MissionResult{}, err
	}

	return MissionResult{
		Rev:             rev,
		Changed:         true,
		PreviousMission: prevMission,
		Mission:         missionName,
		PendingRestart:  false,
	}, nil
}

func (s *Service) renderServerDZForMission(ctx context.Context, inst dbq.Instance, missionName string) ([]byte, error) {
	scfg, err := s.Store.R.GetServerCfg(ctx, inst.ID)
	if err != nil {
		return nil, fmt.Errorf("settings: lendo instance_server_cfg de %s: %w", inst.ID, err)
	}
	if s.Box == nil {
		return nil, errors.New("settings: cofre de segredos nao configurado para gerar serverDZ.cfg")
	}
	adminPw, err := s.Box.Decrypt(scfg.AdminPasswordEnc)
	if err != nil {
		return nil, fmt.Errorf("settings: senha de admin de %s: %w", inst.ID, err)
	}
	var joinPw string
	if scfg.PasswordEnc != nil {
		joinPw, err = s.Box.Decrypt(*scfg.PasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("settings: senha de entrada de %s: %w", inst.ID, err)
		}
	}
	cfg := gamecfg.ServerDZ{
		Hostname:         scfg.Hostname,
		Password:         joinPw,
		AdminPassword:    adminPw,
		MaxPlayers:       int(scfg.MaxPlayers),
		InstanceID:       int(scfg.InstanceIDCfg),
		VerifySignatures: int(scfg.VerifySignatures),
		Disable3rdPerson: scfg.Disable3rdPerson == 1,
		DisableCrosshair: scfg.DisableCrosshair == 1,
		ServerTime:       scfg.ServerTime,
		TimeAccel:        scfg.ServerTimeAccel,
		NightAccel:       scfg.ServerNightAccel,
		SteamQueryPort:   int(inst.QueryPort),
		MissionFolder:    missionName,
		ExtraJSON:        scfg.ExtraJson,
	}
	out, err := cfg.Render()
	if err == nil {
		return out, nil
	}
	// Caso a pasta real em mpmissions/ nao siga o padrao <prefixo>.<mapa> (ex.: pasta custom sem ponto),
	// renderiza os demais parametros validados e aplica o template exato.
	cfg.MissionFolder = "ord.placeholder"
	base, err2 := cfg.Render()
	if err2 != nil {
		return nil, err
	}
	return patchServerDZTemplate(base, missionName), nil
}

func hasPendingContent(ctx context.Context, q *dbq.Queries, instanceID string) (bool, error) {
	n, err := q.CountDraftFiles(ctx, instanceID)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	d, err := q.GetDraft(ctx, instanceID)
	if err == nil && d.Status == "pending_publish" {
		return true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	applying, err := q.CountApplyingBatchesForInstance(ctx, instanceID)
	if err != nil {
		return false, err
	}
	return applying > 0, nil
}

func checkNoPendingContent(ctx context.Context, q *dbq.Queries, instanceID string) error {
	n, err := q.CountDraftFiles(ctx, instanceID)
	if err != nil {
		return err
	}
	if n > 0 {
		return cli.Codef(cli.ExitConflict,
			"ha %d arquivo(s) no rascunho do Editor de Conteudo da instancia %s; publique ou descarte o rascunho antes de trocar a missao", n, instanceID)
	}
	d, err := q.GetDraft(ctx, instanceID)
	if err == nil && d.Status == "pending_publish" {
		return cli.Codef(cli.ExitConflict,
			"ha uma publicacao pendente no Editor de Conteudo da instancia %s; publique ou descarte o rascunho antes de trocar a missao", instanceID)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	applying, err := q.CountApplyingBatchesForInstance(ctx, instanceID)
	if err != nil {
		return err
	}
	if applying > 0 {
		return cli.Codef(cli.ExitConflict,
			"ha uma publicacao de conteudo em andamento na instancia %s; aguarde a conclusao antes de trocar a missao", instanceID)
	}
	return nil
}

func validateMissionName(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return usage("nome de pasta de missao invalido: %q", name)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return usage("nome de pasta de missao invalido (traversal proibido): %q", name)
	}
	if strings.ContainsAny(name, `/\`) {
		return usage("nome de pasta de missao nao pode conter separadores: %q", name)
	}
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" || strings.ContainsRune(name, ':') {
		return usage("nome de pasta de missao nao pode ser caminho absoluto: %q", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(`<>"|?*`, r) {
			return usage("nome de pasta de missao contem caractere proibido: %q", name)
		}
	}
	return nil
}

func evalRealPath(p string) (string, error) {
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	return filepath.Abs(resolved)
}

func isStrictSubdir(realRoot, realTarget string) bool {
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.VolumeName(realRoot), filepath.VolumeName(realTarget)) {
		return false
	}
	rel, err := filepath.Rel(realRoot, realTarget)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func resolveMissionDir(mpDir, realRoot, name string) (string, error) {
	if err := validateMissionName(name); err != nil {
		return "", err
	}
	full := filepath.Join(mpDir, name)
	if _, err := os.Lstat(full); err != nil {
		return "", usage("pasta de missao %q nao existe em mpmissions/", name)
	}
	if depot.IsJunction(full) {
		jTarget, err := depot.ReadJunction(full)
		if err != nil {
			return "", usage("pasta de missao %q e uma junction invalida", name)
		}
		jReal, err := evalRealPath(jTarget)
		if err != nil || !isStrictSubdir(realRoot, jReal) {
			return "", usage("pasta de missao %q aponta para fora de mpmissions/", name)
		}
	}
	realTarget, err := evalRealPath(full)
	if err != nil {
		return "", usage("pasta de missao %q invalida ou link quebrado", name)
	}
	if !isStrictSubdir(realRoot, realTarget) {
		return "", usage("pasta de missao %q aponta para fora de mpmissions/", name)
	}
	fi, err := os.Stat(realTarget)
	if err != nil || !fi.IsDir() {
		return "", usage("missao %q nao e um diretorio valido em mpmissions/", name)
	}
	return realTarget, nil
}

func isRegularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func isDirectory(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func writeFileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	f, err := os.CreateTemp(dir, ".serverDZ.cfg.*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := replaceFile(tmp, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ---------------- patch cirurgico de serverDZ.cfg ----------------

type cfgTokKind int

const (
	tokEOF cfgTokKind = iota
	tokIdent
	tokString
	tokPunct
)

type cfgTok struct {
	kind       cfgTokKind
	start, end int
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentCont(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func nextCfgToken(src []byte, pos int) (cfgTok, int) {
	n := len(src)
	for pos < n {
		b := src[pos]
		// Espacos em branco
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			pos++
			continue
		}
		// Comentario de linha //
		if b == '/' && pos+1 < n && src[pos+1] == '/' {
			pos += 2
			for pos < n && src[pos] != '\n' {
				pos++
			}
			continue
		}
		// Comentario de bloco /* ... */
		if b == '/' && pos+1 < n && src[pos+1] == '*' {
			pos += 2
			for pos+1 < n && (src[pos] != '*' || src[pos+1] != '/') {
				pos++
			}
			if pos+1 < n {
				pos += 2
			} else {
				pos = n
			}
			continue
		}
		// String literal "..." (com aspas dobradas "")
		if b == '"' {
			start := pos
			pos++
			for pos < n {
				if src[pos] == '"' {
					if pos+1 < n && src[pos+1] == '"' {
						pos += 2
						continue
					}
					pos++
					break
				}
				pos++
			}
			return cfgTok{kind: tokString, start: start, end: pos}, pos
		}
		// Identificador
		if isIdentStart(b) {
			start := pos
			pos++
			for pos < n && isIdentCont(src[pos]) {
				pos++
			}
			return cfgTok{kind: tokIdent, start: start, end: pos}, pos
		}
		return cfgTok{kind: tokPunct, start: pos, end: pos + 1}, pos + 1
	}
	return cfgTok{kind: tokEOF, start: n, end: n}, n
}

// patchServerDZTemplate atualiza apenas template = "<missionFolder>"; dentro de class Missions,
// preservando todos os demais parametros, comentarios e quebras de linha do arquivo existente.
func patchServerDZTemplate(existing []byte, missionFolder string) []byte {
	quoted := `"` + missionFolder + `"`
	eol := "\r\n"
	if !bytes.Contains(existing, []byte("\r\n")) && bytes.Contains(existing, []byte("\n")) {
		eol = "\n"
	}

	var toks []cfgTok
	pos := 0
	for {
		t, next := nextCfgToken(existing, pos)
		if t.kind == tokEOF {
			break
		}
		toks = append(toks, t)
		pos = next
	}

	tokText := func(t cfgTok) string { return string(existing[t.start:t.end]) }

	depth := 0
	inMissions := false
	missionsDepth := 0
	missionsCloseIdx := -1
	dayzCloseIdx := -1
	inDayZ := false
	dayzDepth := 0

	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tokPunct {
			switch tokText(t) {
			case "{":
				depth++
			case "}":
				if inDayZ && depth == dayzDepth {
					dayzCloseIdx = t.start
					inDayZ = false
				}
				if inMissions && depth == missionsDepth {
					missionsCloseIdx = t.start
					inMissions = false
				}
				if depth > 0 {
					depth--
				}
			}
			continue
		}
		if !inMissions && depth == 0 && t.kind == tokIdent && strings.EqualFold(tokText(t), "class") {
			if i+2 < len(toks) && toks[i+1].kind == tokIdent && strings.EqualFold(tokText(toks[i+1]), "Missions") &&
				toks[i+2].kind == tokPunct && tokText(toks[i+2]) == "{" {
				inMissions = true
				depth++
				missionsDepth = depth
				i += 2
				continue
			}
		}
		if inMissions && !inDayZ && t.kind == tokIdent && strings.EqualFold(tokText(t), "class") {
			if i+2 < len(toks) && toks[i+1].kind == tokIdent && strings.EqualFold(tokText(toks[i+1]), "DayZ") &&
				toks[i+2].kind == tokPunct && tokText(toks[i+2]) == "{" {
				inDayZ = true
				depth++
				dayzDepth = depth
				i += 2
				continue
			}
		}
		if inMissions && t.kind == tokIdent && strings.EqualFold(tokText(t), "template") {
			if i+2 < len(toks) && toks[i+1].kind == tokPunct && tokText(toks[i+1]) == "=" && toks[i+2].kind == tokString {
				val := toks[i+2]
				out := make([]byte, 0, len(existing)-(val.end-val.start)+len(quoted))
				out = append(out, existing[:val.start]...)
				out = append(out, quoted...)
				out = append(out, existing[val.end:]...)
				return out
			}
		}
	}

	// Se existia bloco class Missions (ou class DayZ) mas sem template = "...", insere nele.
	if dayzCloseIdx >= 0 {
		ins := "\t\ttemplate = " + quoted + ";" + eol
		out := make([]byte, 0, len(existing)+len(ins))
		out = append(out, existing[:dayzCloseIdx]...)
		out = append(out, ins...)
		out = append(out, existing[dayzCloseIdx:]...)
		return out
	}
	if missionsCloseIdx >= 0 {
		ins := "\tclass DayZ" + eol + "\t{" + eol + "\t\ttemplate = " + quoted + ";" + eol + "\t};" + eol
		out := make([]byte, 0, len(existing)+len(ins))
		out = append(out, existing[:missionsCloseIdx]...)
		out = append(out, ins...)
		out = append(out, existing[missionsCloseIdx:]...)
		return out
	}

	// Sem bloco class Missions: anexa ao final preservando todo o conteudo anterior.
	var b bytes.Buffer
	b.Write(existing)
	if len(existing) > 0 && existing[len(existing)-1] != '\n' {
		b.WriteString(eol)
	}
	b.WriteString(eol)
	b.WriteString("class Missions" + eol)
	b.WriteString("{" + eol)
	b.WriteString("\tclass DayZ" + eol)
	b.WriteString("\t{" + eol)
	b.WriteString("\t\ttemplate = " + quoted + ";" + eol)
	b.WriteString("\t};" + eol)
	b.WriteString("};" + eol)
	return b.Bytes()
}
