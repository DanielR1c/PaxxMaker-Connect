package main

// A finished slicer project (3MF from Snapmaker Space and the like): model,
// painting, plate and every setting are in the file. It is sliced as it is —
// only the filaments are replaced by what is loaded in the printer's heads,
// and a few settings may be changed afterwards. (Port of Project3MF.swift.)

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 3MF projects are sliced by Snapmaker Orca, whatever the profile source:
// "ready", "missing" (not installed) or "old" (its command line slices from
// 2.4.1 on), with the version where it can be read.
func project3mfStatus() JSONObject {
	if snapmakerOrcaBinary() == "" {
		return JSONObject{"state": "missing", "version": "", "needs": "2.4.1"}
	}
	state := "old"
	if snapmakerCLIUsable() {
		state = "ready"
	}
	return JSONObject{"state": state, "version": snapmakerOrcaVersion(), "needs": "2.4.1"}
}

// One entry of the archive, at most `limit` bytes ("" when missing or larger).
func zipEntry(zr *zip.Reader, name string, limit int64) []byte {
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		if int64(f.UncompressedSize64) > limit {
			return nil
		}
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		defer rc.Close()
		b, err := io.ReadAll(io.LimitReader(rc, limit+1))
		if err != nil || int64(len(b)) > limit {
			return nil
		}
		return b
	}
	return nil
}

// The start of an entry (the model file is tens of MB; its metadata is at the top).
func zipHead(zr *zip.Reader, name string, n int64) string {
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return ""
		}
		defer rc.Close()
		b, _ := io.ReadAll(io.LimitReader(rc, n))
		return string(b)
	}
	return ""
}

// A value that is a list in one file and a plain string in another.
func projList(v any) []string {
	if s, ok := v.(string); ok {
		return []string{s}
	}
	return toStringSlice(v)
}

func projStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// What the app shows before slicing: who made the file, for which printer,
// its filaments, plates and the plate picture.
func inspectProject(path string) JSONObject {
	zr0, err := zip.OpenReader(path)
	if err != nil {
		return JSONObject{"usable": false, "reason": "no_project"}
	}
	defer zr0.Close()
	zr := &zr0.Reader
	var cfg JSONObject
	raw := zipEntry(zr, "Metadata/project_settings.config", 8<<20)
	if raw == nil || json.Unmarshal(noBOM(raw), &cfg) != nil || cfg == nil {
		return JSONObject{"usable": false, "reason": "no_project"}
	}
	model := zipHead(zr, "3D/3dmodel.model", 6000)
	meta := func(key string) string {
		i := strings.Index(model, `name="`+key+`">`)
		if i < 0 {
			return ""
		}
		rest := model[i+len(`name="`+key+`">`):]
		if j := strings.IndexByte(rest, '<'); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	creator := meta("Application")
	colours := projList(cfg["filament_colour"])
	types := projList(cfg["filament_type"])
	ids := projList(cfg["filament_settings_id"])
	filaments := []JSONObject{}
	for i, c := range colours {
		t := ""
		if i < len(types) {
			t = types[i]
		} else if len(types) > 0 {
			t = types[0]
		}
		p := ""
		if i < len(ids) {
			p = ids[i]
		}
		filaments = append(filaments, JSONObject{"colour": c, "type": t, "profile": p})
	}
	settings := string(zipEntry(zr, "Metadata/model_settings.config", 8<<20))
	plates := strings.Count(settings, "<plate>")
	if plates < 1 {
		plates = 1
	}
	plateName := ""
	if i := strings.Index(settings, `key="plater_name" value="`); i >= 0 {
		rest := settings[i+len(`key="plater_name" value="`):]
		if j := strings.IndexByte(rest, '"'); j >= 0 {
			plateName = rest[:j]
		}
	}
	nozzle := ""
	if l := projList(cfg["nozzle_diameter"]); len(l) > 0 {
		nozzle = l[0]
	}
	// U1 projects of Snapmaker Orca (and Snapmaker Space's, written as
	// Bambu Studio) slice as they are — converting them lost settings such
	// as colours painted only 1 mm deep. Other printers' files, and
	// OrcaSlicer's, carry values its command line rejects: those are
	// converted — the U1's own printer and print settings take the place of
	// the file's (see convertedSettings).
	printer := projStr(cfg["printer_model"])
	own := strings.Contains(printer, "U1") && (strings.HasPrefix(creator, "Snapmaker_Orca") || strings.HasPrefix(creator, "BambuStudio"))
	var target conversionTarget
	convertible := false
	if !own {
		target, convertible = conversionTargetFor(cfg)
	}
	shownPrinter, profile, process := printer, projStr(cfg["printer_settings_id"]), projStr(cfg["print_settings_id"])
	if convertible {
		shownPrinter, profile, process = "Snapmaker U1", target.Machine, target.Process
	}
	out := JSONObject{
		"usable": own || convertible, "creator": creator, "printer_model": shownPrinter,
		"printer_profile": profile, "process": process,
		"converted": !own && convertible, "source_printer": printer,
		"source_process": projStr(cfg["print_settings_id"]),
		"title":          meta("Title"), "plate_name": plateName, "plates": plates,
		"filaments": filaments, "nozzle": nozzle,
		"layer_height": projStr(cfg["layer_height"]),
		// Supports are often switched on per object (with painted supports)
		// while the project's own setting stays off — the objects' setting
		// wins when slicing, so that is what counts.
		"enable_support":        effectiveSupport(projStr(cfg["enable_support"]), settings),
		"support_type":          projStr(cfg["support_type"]),
		"sparse_infill_density": projStr(cfg["sparse_infill_density"]),
		"wall_loops":            projStr(cfg["wall_loops"]),
		"brim_type":             projStr(cfg["brim_type"]),
		"bed_type":              projStr(cfg["curr_bed_type"]),
		"mixing":                projStr(cfg["mixed_filament_definitions"]) != "" || strings.Join(toStringSlice(cfg["mixed_filament_definitions"]), "") != "",
		// The recipes of the mixed colours (Full Spectrum): the app shows what
		// they turn into with the colours loaded.
		"mixed_definitions": projStr(cfg["mixed_filament_definitions"]) + strings.Join(toStringSlice(cfg["mixed_filament_definitions"]), ";"),
	}
	if !own && !convertible {
		out["reason"] = "foreign"
	}
	// Which filaments are really printed (a project may carry colours no part
	// uses) — overall and per plate.
	usedAll, usedPlate := filamentUsage(zr, settings, cfg, len(colours))
	out["used_filaments"] = usedAll
	if png := zipEntry(zr, "Metadata/plate_1.png", 2<<20); png != nil {
		out["thumbnail"] = base64.StdEncoding.EncodeToString(png)
	}
	// Every plate with its name and picture, for the app's plate choice.
	if plates > 1 {
		list := []JSONObject{}
		blocks := strings.Split(settings, "<plate>")[1:]
		for i, block := range blocks {
			if i >= 12 {
				break
			}
			meta := func(key string) string {
				k := `key="` + key + `" value="`
				j := strings.Index(block, k)
				if j < 0 {
					return ""
				}
				rest := block[j+len(k):]
				if e := strings.IndexByte(rest, '"'); e >= 0 {
					return rest[:e]
				}
				return rest
			}
			index := i + 1
			if v, err := strconv.Atoi(meta("plater_id")); err == nil {
				index = v
			}
			used, ok := usedPlate[index]
			if !ok {
				used = usedAll
			}
			item := JSONObject{"index": index, "name": meta("plater_name"), "objects": strings.Count(block, "<model_instance>"), "used": used}
			png := zipEntry(zr, fmt.Sprintf("Metadata/plate_%d_small.png", index), 400<<10)
			if png == nil {
				png = zipEntry(zr, fmt.Sprintf("Metadata/plate_%d.png", index), 1<<20)
			}
			if png != nil {
				item["thumbnail"] = base64.StdEncoding.EncodeToString(png)
			}
			list = append(list, item)
		}
		out["plate_list"] = list
	}
	return out
}

// Writes the loaded filaments into the project's own settings. (Handing them
// to Snapmaker Orca with --load-filaments put values on the wrong heads in
// projects that keep two values per filament — one per nozzle flow variant,
// as colour-mixing projects do: a PETG in head 4 was printed at the PLA
// temperature.) Every per-filament list of the project gets the preset's
// value at this filament's place; where the project has several values per
// filament, the preset's value for the same flow variant is taken, else its
// first.
func applyFilaments(project JSONObject, presets map[int]JSONObject, colours []string) {
	n := len(projList(project["filament_colour"]))
	if n == 0 {
		return
	}
	flows := toStringSlice(project["filament_flow_support"])
	for i, preset := range presets {
		if i >= n {
			continue
		}
		own := toStringSlice(preset["filament_flow_support"])
		for k, v := range preset {
			if strings.HasPrefix(k, "compatible_") || k == "filament_flow_support" || k == "filament_colour" {
				continue
			}
			list := toStringSlice(v)
			if len(list) == 0 {
				continue
			}
			// A list of strings only (decoded, or already written for an earlier head).
			total := -1
			switch x := project[k].(type) {
			case []any:
				total = len(x)
			case []string:
				total = len(x)
			}
			mine := toStringSlice(project[k])
			if len(mine) == 0 || len(mine)%n != 0 || len(mine) != total {
				continue
			}
			per := len(mine) / n
			for j := 0; j < per; j++ {
				pick := j
				if pick > len(list)-1 {
					pick = len(list) - 1
				}
				if per > 1 {
					at := -1
					if len(flows) == n*per && len(list) == len(own) {
						for x, f := range own {
							if f == flows[i*per+j] {
								at = x
								break
							}
						}
					}
					if at >= 0 {
						pick = at
					} else if len(list) < per {
						pick = 0
					}
				}
				mine[i*per+j] = list[pick]
			}
			project[k] = mine
		}
		if ids := toStringSlice(project["filament_settings_id"]); i < len(ids) {
			if name, _ := preset["name"].(string); name != "" {
				ids[i] = name
				project["filament_settings_id"] = ids
			}
		}
		if ids := toStringSlice(project["filament_ids"]); i < len(ids) {
			if id, _ := preset["filament_id"].(string); id != "" {
				ids[i] = id
				project["filament_ids"] = ids
			}
		}
	}
	if cols := toStringSlice(project["filament_colour"]); len(cols) > 0 {
		for i, c := range colours {
			if i < len(cols) && len(c) == 7 {
				cols[i] = c
			}
		}
		project["filament_colour"] = cols
	}
}

// Rewrites the 3MF with the adjusted settings (every other entry is copied
// as it is).
// Whether supports are on: the project's setting, or any object's own.
func effectiveSupport(global, settings string) string {
	if global == "1" || strings.Contains(settings, `key="enable_support" value="1"`) {
		return "1"
	}
	return global
}

var objectSupportRe = regexp.MustCompile(`key="enable_support" value="[01]"`)

// Every object's own supports switch set to on — the app's "Supports" then
// means the whole project, not only its global default.
func supportPatched(settings string, on bool) string {
	v := "0"
	if on {
		v = "1"
	}
	return objectSupportRe.ReplaceAllString(settings, `key="enable_support" value="`+v+`"`)
}

func patchProject(path string, project JSONObject, presets map[int]JSONObject, colours []string, original JSONObject, support *bool) error {
	const entry = "Metadata/project_settings.config"
	fail := errors.New(L("Die Projektdatei konnte nicht angepasst werden.", "The project file could not be adjusted."))
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fail
	}
	if project == nil {
		raw := zipEntry(&zr.Reader, entry, 8<<20)
		if raw == nil || json.Unmarshal(noBOM(raw), &project) != nil || project == nil {
			zr.Close()
			return fail
		}
	}
	applyFilaments(project, presets, colours)
	// "Supports" changed in the app: the project's setting and every object's
	// own one (objects override the project when slicing).
	var modelSettings []byte
	if support != nil {
		project["enable_support"] = map[bool]string{true: "1", false: "0"}[*support]
		if raw := zipEntry(&zr.Reader, "Metadata/model_settings.config", 8<<20); raw != nil {
			if patched := supportPatched(string(raw), *support); patched != string(raw) {
				modelSettings = []byte(patched)
			}
		}
	}
	// A converted project's parts move onto the U1's plates.
	var model []byte
	if original != nil {
		main := zipEntry(&zr.Reader, "3D/3dmodel.model", 200<<20)
		settings := zipEntry(&zr.Reader, "Metadata/model_settings.config", 8<<20)
		if main != nil && settings != nil {
			if moved, ok := relocated(string(main), string(settings), projList(original["printable_area"]), projList(project["printable_area"])); ok {
				model = []byte(moved)
			}
		}
	}
	cfg, err := json.MarshalIndent(project, "", "    ")
	if err != nil {
		zr.Close()
		return fail
	}
	tmp := path + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		zr.Close()
		return fail
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		if f.Name == entry || (model != nil && f.Name == "3D/3dmodel.model") || (modelSettings != nil && f.Name == "Metadata/model_settings.config") {
			data := cfg
			switch f.Name {
			case "3D/3dmodel.model":
				data = model
			case "Metadata/model_settings.config":
				data = modelSettings
			}
			w, err := zw.Create(f.Name)
			if err == nil {
				_, err = w.Write(data)
			}
			if err != nil {
				zw.Close()
				out.Close()
				zr.Close()
				return fail
			}
			continue
		}
		if err := zw.Copy(f); err != nil {
			zw.Close()
			out.Close()
			zr.Close()
			return fail
		}
	}
	err = zw.Close()
	out.Close()
	zr.Close()
	if err != nil {
		return fail
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		return fail
	}
	return nil
}

// POST /v1/projects: the 3MF is stored, looked into, and later sliced as a
// job with `project` in its spec.
func handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, 404, JSONObject{"error": "path"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 512<<20))
	if err != nil || len(body) <= 100 || !bytes.HasPrefix(body, []byte("PK")) {
		writeJSON(w, 400, JSONObject{"error": "3mf"})
		return
	}
	sum := sha256.Sum256(body)
	id := hex.EncodeToString(sum[:])[:24] + ".3mf"
	path := filepath.Join(state.ModelsDir, id)
	_ = os.WriteFile(path, body, 0o644)
	go housekeeping(state.ModelsDir, state.JobsDir)
	info := inspectProject(path)
	info["project"] = id
	info["bytes"] = len(body)
	info["slicer_ok"] = snapmakerCLIUsable()
	state.Log.Add(fmt.Sprintf("%s%v · %v", L("3MF-Projekt empfangen: ", "3MF project received: "), info["printer_model"], info["creator"]))
	writeJSON(w, 200, info)
}

// Slices an uploaded project: spec.project names the file, spec.filaments
// one profile per project filament ("" = keep the project's own),
// spec.filament_colours the colours loaded, spec.overrides the fine tuning.
func (r *SliceRunner) RunProject(job *SliceJob, id string, logf func(string)) {
	job.set(func() {
		job.State = "running"
		job.Stage = "prepare"
		job.Progress = 0.05
		job.Error = ""
		job.ErrorCode = nil
	})
	err := r.runProject(job, id, false, logf)
	if errors.Is(err, errRetryConverted) {
		// A Bambu Studio U1 project Snapmaker Orca would not take as it is.
		logf(fmt.Sprintf("Job %s: %s", job.ID, L("Projekt so nicht lesbar — wird auf den U1 umgestellt und neu gesliced", "project not readable as it is — converting it to the U1 and slicing again")))
		err = r.runProject(job, id, true, logf)
	}
	if err != nil {
		if job.isCancelled() {
			job.set(func() { job.State = "failed"; job.Error = "cancelled"; job.Stage = "failed" })
			return
		}
		job.set(func() { job.State = "failed"; job.Error = err.Error(); job.Stage = "failed" })
		logf(fmt.Sprintf("Job %s %s: %s", job.ID, L("fehlgeschlagen", "failed"), err.Error()))
		return
	}
	logf(fmt.Sprintf("Job %s %s: %v g, %v s", job.ID, L("fertig", "done"), job.Result["filament_g"], job.Result["time_s"]))
}

// errRetryConverted: a U1 project written by Bambu Studio that Snapmaker Orca
// refused as it is — sliced once more, converted like a foreign one.
var errRetryConverted = errors.New("retry converted")

func (r *SliceRunner) runProject(job *SliceJob, id string, forceConversion bool, logf func(string)) error {
	spec := job.Spec
	bin := snapmakerOrcaBinary()
	if bin == "" || !snapmakerCLIUsable() {
		return errors.New(L("3MF-Projekte brauchen Snapmaker Orca 2.4.1 oder neuer auf diesem Computer.",
			"3MF projects need Snapmaker Orca 2.4.1 or newer on this computer."))
	}
	src := filepath.Join(r.ModelsDir, id)
	if !strings.HasSuffix(id, ".3mf") || strings.ContainsAny(id, `/\`) || !fileExists(src) {
		return errors.New(L("Projekt fehlt — bitte noch einmal senden.", "Project missing — please send it again."))
	}
	input := filepath.Join(job.Dir, "input.3mf")
	touchModel(src)
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(input, data, 0o644); err != nil {
		return err
	}
	logf(fmt.Sprintf("Job %s: %sSnapmaker Orca %s", job.ID, L("3MF-Projekt, slicen mit ", "3MF project, slicing with "), snapmakerOrcaVersion()))

	// The project's settings; a project of another printer or slicer gets the
	// U1's, one from an older Snapmaker Orca the settings it lacks.
	var project JSONObject
	creator := ""
	if zr, err := zip.OpenReader(input); err == nil {
		if raw := zipEntry(&zr.Reader, "Metadata/project_settings.config", 8<<20); raw != nil {
			_ = json.Unmarshal(noBOM(raw), &project)
		}
		creator = zipHead(&zr.Reader, "3D/3dmodel.model", 6000)
		zr.Close()
	}
	if project == nil {
		return errors.New(L("Diese Datei enthält keine Projekteinstellungen.", "This file has no project settings."))
	}
	byOrca := strings.Contains(creator, `name="Application">Snapmaker_Orca`)
	byBambu := strings.Contains(creator, `name="Application">BambuStudio`)
	// Snapmaker Space's U1 projects say "BambuStudio": kept as they are too.
	own := !forceConversion && (byOrca || byBambu) && strings.Contains(projStr(project["printer_model"]), "U1")
	converted := false
	var original JSONObject
	var completedKeys []string
	if own {
		project, completedKeys = r.completedProject(project, job.Dir)
		if len(completedKeys) > 0 {
			logf(fmt.Sprintf("Job %s: %s%s", job.ID, L("Projekt aus älterem Snapmaker Orca — ergänzt: ", "project from an older Snapmaker Orca — added: "), strings.Join(completedKeys, ", ")))
		}
	} else {
		job.set(func() { job.Stage = "convert"; job.Progress = 0.1 })
		logf(fmt.Sprintf("Job %s: %s%s%s", job.ID, L("Projekt für ", "project for "), projStr(project["printer_model"]), L(" — wird auf den Snapmaker U1 umgestellt", " — switching it to the Snapmaker U1")))
		original = project
		conv, err := r.convertedSettings(project, job.Dir)
		if err != nil {
			return err
		}
		project = conv
		converted = true
	}

	// The loaded filaments (one profile per project filament, "" keeps the
	// project's own) and their colours go into the project itself.
	presets := map[int]JSONObject{}
	// The filament profiles may come from either program (many keep theirs in
	// OrcaSlicer only) — the slicing is Snapmaker Orca's.
	source, _ := spec["filament_app"].(string)
	app, ok := orcaAppNamed(source)
	if !ok || source == "" {
		app, ok = orcaAppNamed("snapmaker_orca")
	}
	if ok {
		idx := NewProfileIndex(app)
		for i, name := range toStringSlice(spec["filaments"]) {
			if name == "" {
				continue
			}
			f, ok := idx.Resolve("filament", name)
			if !ok || f.MissingParent != "" {
				return errors.New(L("Filamentprofil nicht gefunden: ", "Filament profile not found: ") + name)
			}
			presets[i] = f.Dict
			if b, err := json.Marshal(f.Dict); err == nil {
				_ = os.WriteFile(filepath.Join(job.Dir, fmt.Sprintf("filament_%d.json", i)), b, 0o644)
			}
		}
	}
	colours := []string{}
	okColours := true
	for _, c := range toStringSlice(spec["filament_colours"]) {
		if !strings.HasPrefix(c, "#") {
			c = "#" + c
		}
		if len(c) != 7 {
			okColours = false
		}
		colours = append(colours, c)
	}
	var support *bool
	if over, ok := spec["overrides"].(map[string]interface{}); ok {
		switch v := over["enable_support"].(type) {
		case bool:
			support = &v
		case float64:
			b := v != 0
			support = &b
		case string:
			b := v == "1" || v == "true"
			support = &b
		}
	}
	if converted || len(completedKeys) > 0 || len(presets) > 0 || len(colours) > 0 || support != nil {
		var orig JSONObject
		if converted {
			orig = original
		}
		if err := patchProject(input, project, presets, colours, orig, support); err != nil {
			return err
		}
	}
	args := []string{input, "--allow-newer-file"}
	if len(colours) > 0 && okColours {
		args = append(args, "--filament-colour="+strings.Join(colours, ";"))
	}
	plate := 1
	if f, ok := numOf(spec["plate"]); ok && f >= 1 {
		plate = int(f)
	}
	args = append(args, "--slice", fmt.Sprint(plate), "--outputdir", job.Dir)
	if ov, ok := spec["overrides"].(JSONObject); ok {
		for _, o := range overrides {
			if v, ok := ov[o.key]; ok {
				if a := overrideFlag(o.flag, o.kind, v); a != "" {
					args = append(args, a)
				}
			}
		}
	}
	_ = os.WriteFile(filepath.Join(job.Dir, "cmd.txt"), []byte(bin+" "+strings.Join(args, " ")), 0o644)

	job.set(func() { job.Stage = "slice"; job.Progress = 0.2 })
	logPath := filepath.Join(job.Dir, "orca.log")
	lf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer lf.Close()
	cmd := exec.Command(bin, args...)
	cmd.Dir = job.Dir
	cmd.Stdout, cmd.Stderr = lf, lf
	hideConsole(cmd)
	if err := job.start(cmd); err != nil {
		return fmt.Errorf("Snapmaker Orca: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stages := []struct {
		marker string
		v      float64
	}{{"Slicing", 0.3}, {"Generating perimeters", 0.45}, {"Infilling", 0.6}, {"Generating support", 0.7}, {"Generating G-code", 0.85}, {"export_gcode finished", 0.95}}
	var waitErr error
loop:
	for {
		select {
		case waitErr = <-done:
			break loop
		case <-time.After(400 * time.Millisecond):
			if txt := tailOfFile(logPath, 20000); txt != "" {
				for _, s := range stages {
					if strings.Contains(txt, s.marker) {
						job.set(func() {
							if s.v > job.Progress {
								job.Progress = s.v
							}
						})
					}
				}
			}
		}
	}
	gcode := ""
	if entries, err := os.ReadDir(job.Dir); err == nil {
		for _, e := range entries {
			if strings.EqualFold(filepath.Ext(e.Name()), ".gcode") {
				gcode = filepath.Join(job.Dir, e.Name())
				break
			}
		}
	}
	code := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if !errors.As(waitErr, &ee) {
			return fmt.Errorf("Snapmaker Orca: %w", waitErr)
		}
		code = normaliseExit(ee.ExitCode())
	}
	if code != 0 || gcode == "" {
		if code == 0 {
			code = 1
		}
		c := code
		job.set(func() { job.ErrorCode = &c })
		logText := tailOfFile(logPath, 2000000)
		if own && byBambu && !job.isCancelled() && strings.Contains(logText, "Param values in 3mf/config error") {
			return errRetryConverted
		}
		msg := fmt.Sprintf("Orca Exit %d", code)
		if strings.Contains(logText, "Param values in 3mf/config error") {
			msg += " – " + L("Die Einstellungen in dieser Datei passen nicht zu Snapmaker Orca (anderer Slicer oder anderer Drucker).",
				"The settings in this file do not fit Snapmaker Orca (another slicer or another printer).")
		} else if reason := validateReason(logText); reason != "" {
			msg += " – " + reason
		} else if snapmakerOrcaVersion() == "" && !strings.Contains(logText, "Slicing") {
			// The version cannot be read here, and it stopped before slicing:
			// most likely a Snapmaker Orca whose command line does not work yet.
			msg += " – " + L("Snapmaker Orca konnte das Projekt nicht slicen. Bitte Snapmaker Orca auf 2.4.1 oder neuer aktualisieren.",
				"Snapmaker Orca could not slice the project. Please update Snapmaker Orca to 2.4.1 or newer.")
		} else if known := exitText(code); known != "" {
			msg += " – " + known
		} else {
			var errs []string
			for _, line := range strings.Split(logText, "\n") {
				if strings.Contains(strings.ToLower(line), "error") && !strings.Contains(line, "calc_exclude_triangles") {
					if len(line) > 160 {
						line = line[len(line)-160:]
					}
					errs = append(errs, line)
				}
			}
			if len(errs) > 3 {
				errs = errs[len(errs)-3:]
			}
			if len(errs) > 0 {
				msg += ": " + strings.Join(errs, " | ")
			}
		}
		return errors.New(msg)
	}
	// The project's colours put on other heads than their own (the app's
	// "assign by colour" or a head chosen by hand).
	if tm, ok := toolMapFrom(spec); ok {
		if err := tm.apply(gcode); err != nil {
			return err
		}
		logf(fmt.Sprintf("Job %s: %s%s", job.ID, L("Köpfe zugeordnet: ", "heads assigned: "), tm.pairs()))
	}
	summary := summaryOf(gcode)
	summary["gcode"] = filepath.Base(gcode)
	summary["slicer"] = strings.TrimSpace("Snapmaker Orca " + snapmakerOrcaVersion())
	summary["source"] = "snapmaker_orca"
	summary["project"] = true
	summary["converted"] = converted
	if fi, err := os.Stat(gcode); err == nil {
		summary["size"] = fi.Size()
	} else {
		summary["size"] = 0
	}
	job.set(func() { job.Result = summary; job.State = "done"; job.Progress = 1; job.Stage = "done" })
	return nil
}

// ---- projects of other printers, and of older Snapmaker Orca versions ----

// What the U1 is sliced with in place of a project's own printer and print
// settings.
type conversionTarget struct {
	Machine, Process string
	Filaments        []string
}

// What the author chose and the U1 can keep.
var keptSettings = []string{"layer_height", "initial_layer_print_height", "wall_loops", "top_shell_layers", "bottom_shell_layers",
	"sparse_infill_density", "enable_support", "support_type", "support_threshold_angle",
	"support_on_build_plate_only", "brim_type", "brim_width"}

// The U1's printer, print and filament profiles that take the place of the
// project's — false when Snapmaker Orca's U1 profiles are missing or the
// project needs more filaments than the U1 has heads.
func conversionTargetFor(project JSONObject) (conversionTarget, bool) {
	var t conversionTarget
	if !snapmakerCLIUsable() {
		return t, false
	}
	app, ok := orcaAppNamed("snapmaker_orca")
	if !ok {
		return t, false
	}
	idx := NewProfileIndex(app)
	n := len(projList(project["filament_colour"]))
	if n < 1 || n > 4 {
		return t, false
	}
	nozzle := 0.4
	if l := projList(project["nozzle_diameter"]); len(l) > 0 {
		if v, err := strconv.ParseFloat(l[0], 64); err == nil && v > 0 {
			nozzle = v
		}
	}
	for _, m := range []string{fmt.Sprintf("Snapmaker U1 (%.1f nozzle)", nozzle), "Snapmaker U1 (0.4 nozzle)"} {
		if res, ok := idx.Resolve("machine", m); ok && res.MissingParent == "" {
			t.Machine = m
			break
		}
	}
	if t.Machine == "" {
		return t, false
	}
	tag := strings.TrimPrefix(t.Machine, "Snapmaker U1 ")
	layer := 0.2
	if v, err := strconv.ParseFloat(projStr(project["layer_height"]), 64); err == nil && v > 0 {
		layer = v
	}
	for _, h := range []float64{layer, 0.2} {
		hs := fmt.Sprintf("%.2f", h)
		for _, p := range []string{hs + "mm Standard @Snapmaker U1 " + tag, hs + " Standard @Snapmaker U1 " + tag} {
			if _, ok := idx.Resolve("process", p); ok && t.Process == "" {
				t.Process = p
			}
		}
	}
	if t.Process == "" {
		return t, false
	}
	if _, ok := idx.Resolve("filament", "Generic PLA"); !ok {
		return t, false
	}
	types := projList(project["filament_type"])
	for i := 0; i < n; i++ {
		typ := "PLA"
		if i < len(types) && types[i] != "" {
			typ = strings.ToUpper(types[i])
		} else if len(types) > 0 {
			typ = strings.ToUpper(types[0])
		}
		name := "Generic " + typ
		res, ok := idx.Resolve("filament", name)
		fits := ok && res.MissingParent == ""
		if fits {
			if comp := idx.effectiveCompatible("filament", name); comp != nil {
				fits = false
				for _, c := range comp {
					if c == t.Machine {
						fits = true
					}
				}
			}
		}
		if !fits {
			name = "Generic PLA"
		}
		t.Filaments = append(t.Filaments, name)
	}
	return t, true
}

// A complete U1 settings file as this Snapmaker Orca writes it, for as many
// filaments (and of the same materials) as the project has: a small cube
// sliced through the normal model route and exported as a project. Kept on
// disk per printer, process, filaments and Snapmaker Orca build.
func (r *SliceRunner) projectTemplate(project JSONObject, dir string) JSONObject {
	t, ok := conversionTargetFor(project)
	if !ok {
		return nil
	}
	build := snapmakerOrcaVersion()
	if fi, err := os.Stat(snapmakerOrcaBinary()); err == nil {
		build += "|" + fi.ModTime().UTC().Format(time.RFC3339)
	}
	key := strings.Join(append([]string{t.Machine, t.Process, build}, t.Filaments...), "|")
	sum := sha256.Sum256([]byte(key))
	cached := filepath.Join(r.ModelsDir, "template-"+hex.EncodeToString(sum[:])[:20]+".json")
	if b, err := os.ReadFile(cached); err == nil {
		var o JSONObject
		if json.Unmarshal(b, &o) == nil && o != nil {
			return o
		}
	}
	const cube = "paxx-conversion-cube.stl"
	if cubePath := filepath.Join(r.ModelsDir, cube); !fileExists(cubePath) {
		_ = os.WriteFile(cubePath, cubeSTL(), 0o644)
	}
	colours := []any{}
	for _, c := range projList(project["filament_colour"]) {
		colours = append(colours, c)
	}
	filaments := []any{}
	for _, f := range t.Filaments {
		filaments = append(filaments, f)
	}
	spec := JSONObject{
		"app": "snapmaker_orca", "machine": t.Machine, "process": t.Process, "filaments": filaments,
		"filament_colours": colours, "multi": true,
		"objects": []any{JSONObject{"model": cube, "name": "cube", "extruder": 1.0,
			"transform": []any{1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 0.0, 0.0, 0.0, 1.0, 0.0, 135.0, 135.0, 0.0, 1.0}}},
	}
	helper := NewSliceJob(spec, filepath.Join(dir, "convert"))
	helper.ExportProject = "template.3mf"
	r.Run(helper, func(string) {})
	defer os.RemoveAll(helper.Dir)
	if helper.JSON()["state"] != "done" {
		return nil
	}
	zr, err := zip.OpenReader(filepath.Join(helper.Dir, "template.3mf"))
	if err != nil {
		return nil
	}
	defer zr.Close()
	raw := zipEntry(&zr.Reader, "Metadata/project_settings.config", 8<<20)
	var out JSONObject
	if raw == nil || json.Unmarshal(noBOM(raw), &out) != nil || out == nil {
		return nil
	}
	_ = os.WriteFile(cached, raw, 0o644)
	return out
}

// A project saved by an older Snapmaker Orca lacks settings this one added
// since. Its command line then fills them with values that break the slice —
// Snapmaker Orca 2.4.0 projects lost every tool change ("no wipe tower block
// for adhesiveness category"): the whole model came out in one colour. The
// missing settings are taken from a current U1 settings file; everything the
// project has stays.
func (r *SliceRunner) completedProject(project JSONObject, dir string) (JSONObject, []string) {
	template := r.projectTemplate(project, dir)
	if template == nil {
		return project, nil
	}
	var added []string
	for k, v := range template {
		if _, have := project[k]; !have {
			project[k] = v
			added = append(added, k)
		}
	}
	sort.Strings(added)
	return project, added
}

// A project made for another printer (Bambu Studio's X1C file, an OrcaSlicer
// project…): model, painting, the colour of every part and the plate stay —
// the printer and print settings become the U1's, with the author's layer
// height, walls, infill, supports and brim. Snapmaker Orca's command line
// refuses such a file as it is ("Param values in 3mf/config error") and
// crashes when the U1's settings are loaded on top; a complete settings file
// written by Snapmaker Orca itself works.
func (r *SliceRunner) convertedSettings(project JSONObject, dir string) (JSONObject, error) {
	out := r.projectTemplate(project, dir)
	if out == nil {
		return nil, errors.New(L("Dieses Projekt ist für einen anderen Drucker eingerichtet und ließ sich nicht auf den Snapmaker U1 umstellen.",
			"This project is set up for another printer and could not be switched to the Snapmaker U1."))
	}
	for _, k := range keptSettings {
		theirs, ok1 := project[k].(string)
		_, ok2 := out[k].(string)
		if ok1 && ok2 && theirs != "" {
			out[k] = theirs
		}
	}
	return out, nil
}

// A 10 mm cube as binary STL.
func cubeSTL() []byte {
	v := [][3]float32{{0, 0, 0}, {10, 0, 0}, {10, 10, 0}, {0, 10, 0}, {0, 0, 10}, {10, 0, 10}, {10, 10, 10}, {0, 10, 10}}
	t := [][3]int{{0, 2, 1}, {0, 3, 2}, {4, 5, 6}, {4, 6, 7}, {0, 1, 5}, {0, 5, 4}, {1, 2, 6}, {1, 6, 5}, {2, 3, 7}, {2, 7, 6}, {3, 0, 4}, {3, 4, 7}}
	buf := new(bytes.Buffer)
	buf.Write(make([]byte, 80))
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(t)))
	for _, tri := range t {
		_ = binary.Write(buf, binary.LittleEndian, [3]float32{0, 0, 0})
		for _, i := range tri {
			_ = binary.Write(buf, binary.LittleEndian, v[i])
		}
		buf.Write([]byte{0, 0})
	}
	return buf.Bytes()
}

// Some of Snapmaker Orca's own profile files start with a UTF-8 byte order
// mark ("0.20mm Standard @Snapmaker U1 (0.4 nozzle)", fdm_process_common).
// Go's JSON reader refuses it, so those profiles were missing here.
func noBOM(b []byte) []byte { return bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")) }

// Which head prints which of the project's filaments. The project is sliced
// with its own numbering — filament i as tool i, each with the profile and
// colour of the head it goes to — and the G-code then speaks of the heads:
// tool changes, temperatures and the U1's own commands (EXTRUDER=, INDEX=),
// and the per-filament lists at the end (types, colours, grams …) put in head
// order, so the printer checks each head against what is loaded there.
type toolMap struct {
	// slot → head. Up to four filaments: a full permutation of 0…3. More
	// (a project spread over plates, e.g. eight colours on four heads): one
	// head per filament printed on this plate, -1 for the others; two
	// filaments may share a head (printed with its spool).
	to    []int
	slots int
	// More filaments than heads: the G-code names filaments T0…T31, its
	// per-filament lists have one entry per filament.
	wide        bool
	headTypes   []string
	headColours []string
}

// unmappedError: a filament printed in the G-code that no head was given for.
type unmappedError struct{ slots []int }

func (e unmappedError) Error() string {
	var n []string
	for _, s := range e.slots {
		n = append(n, strconv.Itoa(s+1))
	}
	names := strings.Join(n, ", ")
	return L("Diese Platte druckt auch Filament "+names+" — dafür ist kein Kopf gewählt. Ordne ihm in der App einen Kopf zu.",
		"This plate also prints filament "+names+" — no head is chosen for it. Give it a head in the app.")
}

func toolMapFrom(spec JSONObject) (toolMap, bool) {
	var tm toolMap
	raw, ok := spec["tool_map"].([]any)
	if !ok || len(raw) == 0 || len(raw) > 32 {
		return tm, false
	}
	tm.headTypes = toStringSlice(spec["head_types"])
	for _, c := range toStringSlice(spec["head_colours"]) {
		if !strings.HasPrefix(c, "#") {
			c = "#" + c
		}
		tm.headColours = append(tm.headColours, c)
	}
	if len(raw) > 4 {
		hasAny := false
		for _, v := range raw {
			f, ok := numOf(v)
			h := int(f)
			if !ok || h < -1 || h > 3 {
				return toolMap{}, false
			}
			if h >= 0 {
				hasAny = true
			}
			tm.to = append(tm.to, h)
		}
		if !hasAny {
			return toolMap{}, false
		}
		tm.slots = len(tm.to)
		tm.wide = true
		return tm, true
	}
	seen := map[int]bool{}
	for _, v := range raw {
		f, ok := numOf(v)
		h := int(f)
		if !ok || h < 0 || h > 3 || seen[h] {
			return toolMap{}, false
		}
		seen[h] = true
		tm.to = append(tm.to, h)
	}
	tm.slots = len(tm.to)
	for h := 0; h < 4; h++ {
		if !seen[h] {
			tm.to = append(tm.to, h)
		}
	}
	identity := true
	for i, h := range tm.to {
		if i != h {
			identity = false
		}
	}
	if identity {
		return toolMap{}, false
	}
	return tm, true
}

func (tm toolMap) pairs() string {
	var p []string
	for i := 0; i < tm.slots; i++ {
		if tm.to[i] >= 0 {
			p = append(p, fmt.Sprintf("%d→%d", i+1, tm.to[i]+1))
		}
	}
	return strings.Join(p, ", ")
}

var (
	toolListRe = regexp.MustCompile(`^; (filament[ _][^=:]*|nozzle_temperature[a-z_]*|extruder_colour)( = |: )(.*)$`)
)

func (tm toolMap) remap(s string) string {
	return tm.remapMissing(s, map[int]bool{})
}

func (tm toolMap) remapMissing(s string, missing map[int]bool) string {
	// Snapmaker Orca switches every head's heater off by the head's own
	// number ("M104 S0 T2 A0", all four) — not a filament.
	if tm.wide && strings.HasPrefix(s, "M104 S0 T") && strings.HasSuffix(s, " A0") {
		return s
	}
	word := func(c byte) bool {
		return c == '_' || (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	var out strings.Builder
	last := 0
	for i := 0; i < len(s); i++ {
		if i > 0 && word(s[i-1]) {
			continue
		}
		for _, p := range []string{"T", "EXTRUDER=", "INDEX="} {
			d := i + len(p)
			if d >= len(s) || s[i:d] != p || !digit(s[d]) {
				continue
			}
			e := d + 1
			if e < len(s) && digit(s[e]) {
				e++
			}
			if e < len(s) && digit(s[e]) {
				break // three digits: not a tool
			}
			n, _ := strconv.Atoi(s[d:e])
			head := -1
			if tm.wide {
				// EXTRUDER= names the U1's four heads themselves (start
				// sequence: preheat, feed, calibrate every head) — kept.
				if p == "EXTRUDER=" || n >= tm.slots {
					break
				}
				if tm.to[n] < 0 {
					missing[n] = true
					break
				}
				head = tm.to[n]
			} else {
				if n >= 4 {
					break
				}
				head = tm.to[n]
			}
			out.WriteString(s[last:d])
			out.WriteString(strconv.Itoa(head))
			last = e
			i = e - 1
			break
		}
	}
	out.WriteString(s[last:])
	return out.String()
}

func (tm toolMap) list(s string) (string, bool) {
	m := toolListRe.FindStringSubmatch(s)
	if m == nil {
		return s, false
	}
	key, sep, value := m[1], m[2], m[3]
	delim := ","
	if strings.Contains(value, ";") {
		delim = ";"
	} else if strings.Contains(value, ", ") {
		delim = ", "
	}
	items := strings.Split(value, delim)
	if len(items) != tm.slots || (tm.slots == 1 && tm.to[0] == 0) {
		return s, false
	}
	width := len(items)
	if tm.wide {
		width = 4
	} else {
		for i := 0; i < tm.slots; i++ {
			if tm.to[i]+1 > width {
				width = tm.to[i] + 1
			}
		}
	}
	amount := strings.HasPrefix(key, "filament used") || strings.HasPrefix(key, "filament cost") || strings.HasPrefix(key, "filament_used")
	heads := make([]*string, width)
	for slot := range items {
		h := tm.to[slot]
		if h < 0 || h >= width {
			continue
		}
		v := items[slot]
		if heads[h] != nil {
			// Two filaments on one head: amounts add up, the rest is the first's.
			if amount {
				a, e1 := strconv.ParseFloat(strings.TrimSpace(*heads[h]), 64)
				b, e2 := strconv.ParseFloat(strings.TrimSpace(v), 64)
				if e1 == nil && e2 == nil {
					sum := fmt.Sprintf("%.2f", a+b)
					heads[h] = &sum
				}
			}
			continue
		}
		heads[h] = &v
	}
	filled := make([]string, width)
	for h, v := range heads {
		switch {
		case v != nil:
			filled[h] = *v
		case key == "filament_type" && h < len(tm.headTypes) && tm.headTypes[h] != "":
			filled[h] = tm.headTypes[h]
		case key == "filament_colour" && h < len(tm.headColours) && len(tm.headColours[h]) == 7:
			filled[h] = tm.headColours[h]
		case amount:
			filled[h] = "0.00"
		default:
			filled[h] = items[0]
		}
	}
	return "; " + key + sep + strings.Join(filled, delim), true
}

func (tm toolMap) apply(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	missing := map[int]bool{}
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, ";") {
			if v, ok := tm.list(l); ok {
				lines[i] = v
			}
		} else if strings.Contains(l, "T") || strings.Contains(l, "EXTRUDER=") || strings.Contains(l, "INDEX=") {
			lines[i] = tm.remapMissing(l, missing)
		}
	}
	if len(missing) > 0 {
		var e unmappedError
		for n := range missing {
			e.slots = append(e.slots, n)
		}
		sort.Ints(e.slots)
		return e
	}
	return os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644)
}

// The painted states in an object's triangles ("4" = filament 1, "8" = 2,
// "0C" = 3, "1C" = 4 …; split triangles carry their children's).
// For each painted state, how many triangles carry it.
func paintStateCounts(codes []string) map[int]int {
	count := map[int]int{}
	memo := map[string]map[int]bool{}
	for _, code := range codes {
		st, ok := memo[code]
		if !ok {
			st = paintStates(map[string]bool{code: true})
			memo[code] = st
		}
		for s := range st {
			count[s]++
		}
	}
	return count
}

func paintStates(codes map[string]bool) map[int]bool {
	out := map[int]bool{}
	for code := range codes {
		var nib []int
		for i := len(code) - 1; i >= 0; i-- {
			v, err := strconv.ParseInt(string(code[i]), 16, 64)
			if err == nil {
				nib = append(nib, int(v))
			}
		}
		for i := 0; i < len(nib); {
			n := nib[i]
			i++
			if n&3 != 0 {
				continue // split: its children follow
			}
			st := n >> 2
			if st == 3 && i < len(nib) {
				st = nib[i] + 3
				i++
			}
			out[st] = true
		}
	}
	return out
}

var (
	reObject   = regexp.MustCompile(`(?s)<object id="(\d+)"[^>]*>(.*?)</object>`)
	rePath     = regexp.MustCompile(`p:path="/?([^"]+)"`)
	rePaint    = regexp.MustCompile(`paint_color="([0-9A-Fa-f]+)"`)
	reExtruder = regexp.MustCompile(`key="extruder" value="(\d+)"`)
	rePlateID  = regexp.MustCompile(`key="plater_id" value="(\d+)"`)
	reObjectID = regexp.MustCompile(`key="object_id" value="(\d+)"`)
	reItem     = regexp.MustCompile(`<item objectid="(\d+)"[^>]*?transform="([^"]*)"`)
)

// Filaments printed overall and per plate (0-based): the parts' own
// filaments, painted ones, and filaments set for walls, infill or supports.
// A project that mixes colours uses them all.
func filamentUsage(zr *zip.Reader, settings string, cfg JSONObject, n int) ([]int, map[int][]int) {
	everything := make([]int, n)
	for i := range everything {
		everything[i] = i
	}
	if n <= 1 || projStr(cfg["mixed_filament_definitions"]) != "" || strings.Join(toStringSlice(cfg["mixed_filament_definitions"]), "") != "" {
		return everything, map[int][]int{}
	}
	// Only supports take a filament of their own project-wide. Walls and
	// infill follow the object's (or the painted) filament — Orca sets
	// wall/infill_filament per region from it, the project's "1" is unused.
	features := map[int]bool{}
	for _, k := range []string{"support_filament", "support_interface_filament"} {
		if l := projList(cfg[k]); len(l) > 0 {
			if v, err := strconv.Atoi(l[0]); err == nil && v > 0 {
				features[v] = true
			}
		}
	}
	main := string(zipEntry(zr, "3D/3dmodel.model", 200<<20))
	files := map[string][]string{}
	for _, m := range reObject.FindAllStringSubmatch(main, -1) {
		var paths []string
		for _, p := range rePath.FindAllStringSubmatch(m[2], -1) {
			paths = append(paths, p[1])
		}
		if len(paths) == 0 {
			paths = []string{"3D/3dmodel.model"}
		}
		files[m[1]] = paths
	}
	// Per mesh file: the painted states, and whether a real part of it is
	// left unpainted (then the object's own filament is printed too).
	type meshPaint struct {
		states map[int]bool
		bare   bool
	}
	statesOf := map[string]meshPaint{}
	states := func(path string) meshPaint {
		if s, ok := statesOf[path]; ok {
			return s
		}
		text := main
		if path != "3D/3dmodel.model" {
			text = string(zipEntry(zr, path, 400<<20))
		}
		var codes []string
		for _, m := range rePaint.FindAllStringSubmatch(text, -1) {
			codes = append(codes, m[1])
		}
		triangles := strings.Count(text, "<triangle ")
		// A colour on a few stray triangles (a slip of the brush, a few left
		// unpainted) prints nothing: it counts from 0.05 % of the mesh, at
		// least 3 triangles.
		enough := int(math.Ceil(float64(triangles) * 0.0005))
		if enough < 3 {
			enough = 3
		}
		s := meshPaint{states: map[int]bool{}, bare: len(codes) == 0 || triangles-len(codes) >= enough}
		for st, c := range paintStateCounts(codes) {
			if c >= enough {
				s.states[st] = true
			}
		}
		statesOf[path] = s
		return s
	}
	used := map[string]map[int]bool{}
	for _, m := range reObject.FindAllStringSubmatch(settings, -1) {
		// Parts' own filaments; the object's only where a part of it is not
		// painted over.
		set := map[int]bool{}
		own := 1
		for i, e := range reExtruder.FindAllStringSubmatch(m[2], -1) {
			if v, err := strconv.Atoi(e[1]); err == nil {
				// "0" means "the default": filament 1 for the object,
				// the object's own for a part.
				if i == 0 {
					own = max(1, v)
				} else if v == 0 {
					set[own] = true
				} else {
					set[v] = true
				}
			}
		}
		meshes := files[m[1]]
		if len(meshes) == 0 {
			set[own] = true
		}
		for _, p := range meshes {
			mp := states(p)
			if mp.bare {
				set[own] = true
			}
			for st := range mp.states {
				if st == 0 {
					set[own] = true
				} else {
					set[st] = true
				}
			}
		}
		for f := range features {
			set[f] = true
		}
		used[m[1]] = set
	}
	toList := func(set map[int]bool) []int {
		var l []int
		for v := range set {
			if v-1 >= 0 && v-1 < n {
				l = append(l, v-1)
			}
		}
		sort.Ints(l)
		return l
	}
	perPlate := map[int][]int{}
	all := map[int]bool{}
	for i, block := range strings.Split(settings, "<plate>")[1:] {
		index := i + 1
		if m := rePlateID.FindStringSubmatch(block); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil {
				index = v
			}
		}
		set := map[int]bool{}
		for _, o := range reObjectID.FindAllStringSubmatch(block, -1) {
			for v := range used[o[1]] {
				set[v] = true
				all[v] = true
			}
		}
		if l := toList(set); len(l) > 0 {
			perPlate[index] = l
		} else {
			perPlate[index] = everything
		}
	}
	if l := toList(all); len(l) > 0 {
		return l, perPlate
	}
	return everything, perPlate
}

// The parts of a converted project moved onto the U1's plates: each stays
// where it was relative to its plate's centre (Bambu Studio and Orca lay
// plates out in a grid, a fifth of the bed apart — with the U1's bed the
// second plate starts somewhere else).
func relocated(model, settings string, oldArea, newArea []string) (string, bool) {
	area := func(a []string) ([4]float64, bool) {
		var r [4]float64
		var xs, ys []float64
		for _, p := range a {
			xy := strings.Split(p, "x")
			if len(xy) != 2 {
				continue
			}
			x, e1 := strconv.ParseFloat(xy[0], 64)
			y, e2 := strconv.ParseFloat(xy[1], 64)
			if e1 == nil && e2 == nil {
				xs = append(xs, x)
				ys = append(ys, y)
			}
		}
		if len(xs) < 3 {
			return r, false
		}
		r = [4]float64{xs[0], ys[0], xs[0], ys[0]}
		for i := range xs {
			r[0] = math.Min(r[0], xs[i])
			r[1] = math.Min(r[1], ys[i])
			r[2] = math.Max(r[2], xs[i])
			r[3] = math.Max(r[3], ys[i])
		}
		return r, true
	}
	o, ok1 := area(oldArea)
	nw, ok2 := area(newArea)
	if !ok1 || !ok2 || o == nw {
		return model, false
	}
	plateOf := map[string]int{}
	blocks := strings.Split(settings, "<plate>")[1:]
	for i, b := range blocks {
		index := i
		if m := rePlateID.FindStringSubmatch(b); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil {
				index = v - 1
			}
		}
		for _, obj := range reObjectID.FindAllStringSubmatch(b, -1) {
			plateOf[obj[1]] = index
		}
	}
	count := len(blocks)
	if count < 1 {
		count = 1
	}
	root := math.Sqrt(float64(count))
	cols := int(math.Round(root))
	if root > math.Round(root) {
		cols++
	}
	if cols < 1 {
		cols = 1
	}
	origin := func(plate int, a [4]float64) (float64, float64) {
		w, d := a[2]-a[0], a[3]-a[1]
		return float64(plate%cols) * w * 1.2, -float64(plate/cols) * d * 1.2
	}
	ocx, ocy := (o[0]+o[2])/2, (o[1]+o[3])/2
	ncx, ncy := (nw[0]+nw[2])/2, (nw[1]+nw[3])/2
	changed := false
	out := reItem.ReplaceAllStringFunc(model, func(item string) string {
		m := reItem.FindStringSubmatch(item)
		t := strings.Fields(m[2])
		if len(t) != 12 {
			return item
		}
		x, e1 := strconv.ParseFloat(t[9], 64)
		y, e2 := strconv.ParseFloat(t[10], 64)
		if e1 != nil || e2 != nil {
			return item
		}
		plate := plateOf[m[1]]
		ox, oy := origin(plate, o)
		nx, ny := origin(plate, nw)
		t[9] = strconv.FormatFloat(nx+(x-ox)-ocx+ncx, 'f', 6, 64)
		t[10] = strconv.FormatFloat(ny+(y-oy)-ocy+ncy, 'f', 6, 64)
		changed = true
		return strings.Replace(item, m[2], strings.Join(t, " "), 1)
	})
	return out, changed
}
