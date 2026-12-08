package main

// test 命令：三种格式各导一份 -> 合并导出成一份 -> 内部逐格校验 -> 全对才回 ok。
//
// 用法：
//   test                     询问导到哪里（然后跑完整流程）
//   test <x> <y> <z>         同上，坐标直接给
//   test ~ ~ ~ / test here   以「我们记下的位置」为基准
//   test mcworld|bdx|schematic [x y z]   只导其中一种（不导出、不校验）
//
// 摆放（"紧挨着"）：
//   .mcworld     -> O
//   .bdx（地铁） -> O + (140, 0, 0)
//   .schematic   -> O + (240, 0, 0)
//
// 校验：把三个源文件按其偏移映射到世界坐标，与「导出的那份合并文件」逐格比对，
//       missing / extra / diff 全为 0 才输出 ok。

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"nc/internal/assets"
	"nc/internal/building"
)

// 四份样例编进二进制（cmd/a/testdata 下），不再依赖外部 assets 目录。
//
//go:embed testdata/*
var testdataFS embed.FS

type testSample struct {
	label string
	key   string
	offX  int
	offZ  int
	write func() (string, error)
	data  func() []byte
}

func (a *App) cmdTest(args []string) error {
	// (1) 可选：只测某一种（只导，不导出不校验）
	only := ""
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "mcworld", "bdx", "schematic", "schem":
			only = strings.ToLower(args[0])
			args = args[1:]
		}
	}

	// (2) 坐标
	var raw string
	if len(args) >= 3 {
		raw = strings.Join(args[:3], " ")
	} else if len(args) == 1 && strings.EqualFold(args[0], "here") {
		raw = "~ ~ ~"
	} else {
		fmt.Println("  要把内嵌建筑导入到哪里？（四种格式挨着摆放，导完会逐份+合并导出并自检）")
		fmt.Println("  输入坐标：x y z（支持 ~ 表示相对当前位置；直接回车 = 当前位置）")
		fmt.Print("  坐标> ")
		raw = strings.TrimSpace(a.ask())
		if raw == "" {
			raw = "~ ~ ~"
		}
		if a.eof && raw == "" {
			return nil
		}
	}
	origin, err := a.parseOrigin(raw)
	if err != nil {
		return err
	}
	// load1 会把 X/Z 向下对齐到 16，这里先对齐，后面所有偏移与导出窗口都用同一套坐标，
	// 否则导出窗口会整体错位（实测错 4 格就足以让逐格校验全红）。
	origin[0] &^= 15
	origin[2] &^= 15

	// 临时文件必须保留原文件名：.mcworld 解析器要求
	// 「名称@[x,y,z]~[x,y,z].mcworld」，改成 nctest-xxx.mcworld 会直接解析失败。
	var tempDirs []string
	mk := func(fsPath string) func() (string, error) {
		return func() (string, error) {
			b, err := testdataFS.ReadFile(fsPath)
			if err != nil {
				return "", err
			}
			if len(b) == 0 {
				return "", fmt.Errorf("内嵌样例 %s 为空", fsPath)
			}
			dir, err := os.MkdirTemp("", "nctest-*")
			if err != nil {
				return "", err
			}
			tempDirs = append(tempDirs, dir)
			p := filepath.Join(dir, filepath.Base(fsPath))
			if err := os.WriteFile(p, b, 0o644); err != nil {
				return "", err
			}
			return p, nil
		}
	}
	dataOf := func(fsPath string) func() []byte {
		return func() []byte { b, _ := testdataFS.ReadFile(fsPath); return b }
	}
	const (
		mcworldPath = "testdata/Standard_Attack_Sample5@[0,-64,0]~[133,-58,54].mcworld"
		bdxPath     = "testdata/色盲派对精美版.bdx"
		schemPath   = "testdata/hypixelPVP1.schematic"
		spongePath  = "testdata/核镇.schem"
	)
	samples := []testSample{
		{label: "mcworld（标准建筑）", key: "mcworld", offX: 0, offZ: 0, write: mk(mcworldPath), data: dataOf(mcworldPath)},
		{label: "bdx（小进地铁主城）", key: "bdx", offX: 144, offZ: 0, write: mk(bdxPath), data: dataOf(bdxPath)},
		{label: "schematic（hypixelPVP）", key: "schematic", offX: 256, offZ: 0, write: mk(schemPath), data: dataOf(schemPath)},
		{label: "schem（Sponge 核镇）", key: "schem", offX: 512, offZ: 0, write: mk(spongePath), data: dataOf(spongePath)},
	}

	// 导入前先离线预检四份样例能否解析，坏样例立刻报错（避免连上服才发现格式不支持）。
	for _, s := range samples {
		if only != "" && s.key != only {
			continue
		}
		path, err := s.write()
		if err != nil {
			return fmt.Errorf("%s 展开失败: %w", s.label, err)
		}
		v, err := building.Open(path)
		_ = os.RemoveAll(filepath.Dir(path))
		if err != nil {
			return fmt.Errorf("样例预检失败（%s）：%v", s.label, err)
		}
		fmt.Printf("  预检 %-22s %dx%dx%d\n", s.label, v.Width, v.Height, v.Length)
	}

	a.startImport("test 四格式", func() error {
		defer func() {
			for _, d := range tempDirs {
				_ = os.RemoveAll(d)
			}
		}()
		type loaded struct {
			Label string
			V     *building.Volume
			OffX  int
			OffZ  int
			Path  string
		}
		var done []loaded

		// (3) 逐个导入
		for _, s := range samples {
			if only != "" && s.key != only {
				continue
			}
			path, err := s.write()
			if err != nil {
				return fmt.Errorf("%s 展开失败: %w", s.label, err)
			}
			v, err := building.Open(path)
			if err != nil {
				fmt.Printf("  %s 解析失败：%v\n", s.label, err)
				if only == "" {
					return fmt.Errorf("%s 解析失败（该格式可能已不再支持）", s.label)
				}
				continue
			}
			fmt.Printf("\n  -- %s --  %dx%dx%d，内嵌 %.1f MB\n",
				s.label, v.Width, v.Height, v.Length, float64(len(s.data()))/1048576)
			at := [3]int{origin[0] + s.offX, origin[1], origin[2] + s.offZ}
			fmt.Printf("  导入到 (%d,%d,%d)...\n", at[0], at[1], at[2])
			// 必须走 cmdLoad1：它带「被踢后自动重连 + 按片续导」的循环；
			// 直接调 runLoad1 的话，一次断链就会把整份导入废掉（实测 schematic 在第 17 片断了）。
			loadArgs := append([]string{path, "set"}, strconv.Itoa(at[0]), strconv.Itoa(at[1]), strconv.Itoa(at[2]))
			// 这一套是回归用：按 nc 本来的行为导（cmdLoad1 自带的重连逻辑），
			// 不在这里为特定建筑追加额外补救，避免「为了过检查而过检查」。
			if err := a.cmdLoad1(loadArgs); err != nil {
				fmt.Printf("  %s 导入失败：%v\n", s.label, err)
				if only == "" {
					// 异常明细落到工作目录的 nctest-log.txt（导出文件本身不展示）
					logPath := filepath.Join(os.TempDir(), "nctest-log.txt")
					_ = os.WriteFile(logPath, []byte(fmt.Sprintf("test 导入失败\n阶段：%s\n错误：%v\n", s.label, err)), 0o644)
					return fmt.Errorf("%s 导入失败（明细见 nctest-log.txt）", s.label)
				}
				continue
			}
			fmt.Printf("  %s 导入完成\n", s.label)

			done = append(done, loaded{Label: s.label, V: v, OffX: at[0], OffZ: at[2], Path: path})
		}

		if len(done) == 0 {
			return nil
		}

		// (4a) 每份单独导出，确认导出文件存在且非空
		perDir, err := os.MkdirTemp("", "nc-test-per-")
		if err != nil {
			return fmt.Errorf("建临时目录失败: %w", err)
		}
		defer os.RemoveAll(perDir)
		for i, d := range done {
			name := fmt.Sprintf("nctest%d", i+1)
			x1, y1, z1 := d.OffX, origin[1], d.OffZ
			x2 := d.OffX + d.V.Width - 1
			y2 := origin[1] + d.V.Height - 1
			z2 := d.OffZ + d.V.Length - 1
			if err := a.cmdExport([]string{name, strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(z1),
				strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(z2), perDir}); err != nil {
				return fmt.Errorf("%s 单独导出失败: %w", d.Label, err)
			}
			ents, _ := os.ReadDir(perDir)
			found := false
			for _, e := range ents {
				if info, ierr := e.Info(); ierr == nil && strings.HasPrefix(e.Name(), name) && strings.HasSuffix(strings.ToLower(e.Name()), ".mcworld") && info.Size() > 0 {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("%s 单独导出文件缺失或为空", d.Label)
			}
			fmt.Printf("  单独导出 %s -> %s.mcworld 检查通过\n", d.Label, name)
		}

		// (4) 合并导出成一份
		minX, minY, minZ := done[0].OffX, origin[1], done[0].OffZ
		maxX, maxY, maxZ := minX, minY, minZ
		for _, d := range done {
			if d.OffX < minX {
				minX = d.OffX
			}
			if d.OffZ < minZ {
				minZ = d.OffZ
			}
			if e := d.OffX + d.V.Width - 1; e > maxX {
				maxX = e
			}
			if e := origin[1] + d.V.Height - 1; e > maxY {
				maxY = e
			}
			if e := d.OffZ + d.V.Length - 1; e > maxZ {
				maxZ = e
			}
		}
		fmt.Printf("\n  合并导出 %dx%dx%d -> (%d,%d,%d)~(%d,%d,%d)\n",
			maxX-minX+1, maxY-minY+1, maxZ-minZ+1, minX, minY, minZ, maxX, maxY, maxZ)

		dir, err := os.MkdirTemp("", "nc-test-export-")
		if err != nil {
			return fmt.Errorf("建临时目录失败: %w", err)
		}
		// 校验用的导出是中间产物，返回时清理
		defer os.RemoveAll(dir)
		name := "nctest"
		if err := a.cmdExport([]string{name, strconv.Itoa(minX), strconv.Itoa(minY), strconv.Itoa(minZ),
			strconv.Itoa(maxX), strconv.Itoa(maxY), strconv.Itoa(maxZ), dir}); err != nil {
			return fmt.Errorf("合并导出失败: %w", err)
		}
		outPath := filepath.Join(dir, name+".mcworld")
		if _, err := os.Stat(outPath); err != nil {
			// 导出器可能换了命名，扫一下目录
			ents, _ := os.ReadDir(dir)
			for _, e := range ents {
				if strings.HasSuffix(strings.ToLower(e.Name()), ".mcworld") {
					outPath = filepath.Join(dir, e.Name())
					break
				}
			}
		}

		// (5) 重新打开导出的文件做逐格校验
		ev, err := building.Open(outPath)
		if err != nil {
			return fmt.Errorf("打开导出的合并文件失败: %w", err)
		}
		type src struct {
			Label string
			V     *building.Volume
			OffX  int
			OffZ  int
		}
		var srcs []struct {
			Label string
			V     *building.Volume
			OffX  int
			OffY  int
			OffZ  int
		}
		for _, d := range done {
			srcs = append(srcs, struct {
				Label string
				V     *building.Volume
				OffX  int
				OffY  int
				OffZ  int
			}{d.Label, d.V, d.OffX, minY, d.OffZ})
		}
		// 打开后先自检一遍：导出体积的尺寸与非空气数量，和实际写入是否一致
		nonAir := 0
		for yy := 0; yy < ev.Height; yy++ {
			for zz := 0; zz < ev.Length; zz++ {
				for xx := 0; xx < ev.Width; xx++ {
					ii := ev.IndexAt(xx, yy, zz)
					if int(ii) >= 0 && int(ii) < len(ev.Palette) && paletteKey(ev.Palette[ii]) != "" {
						nonAir++
					}
				}
			}
		}
		fmt.Printf("  导出体积 %dx%dx%d，非空气 %d\n", ev.Width, ev.Height, ev.Length, nonAir)
		res := verifyExport(ev, minX, minY, minZ, srcs)

		fmt.Printf("\n  逐格校验：比对 %d 格\n", res.Checked)
		fmt.Printf("    缺失 %d   多出 %d   不同 %d\n", res.Missing, res.Extra, res.Diff)
		for _, line := range res.First {
			fmt.Println("    . " + line)
		}
		if res.OK() {
			fmt.Println("\n  ok")
			return nil
		}
		// 有异常：明细写到导出文件同目录下的 nctest-log.txt（导出文件本身不展示）
		logPath := filepath.Join(dir, "nctest-log.txt")
		var b strings.Builder
		fmt.Fprintf(&b, "test 校验未通过\n缺失 %d  多出 %d  不同 %d  比对 %d 格\n\n",
			res.Missing, res.Extra, res.Diff, res.Checked)
		for _, line := range res.First {
			b.WriteString(line + "\n")
		}
		_ = os.WriteFile(logPath, []byte(b.String()), 0o644)
		return fmt.Errorf("校验未通过：缺失 %d / 多出 %d / 不同 %d（明细见 nctest-log.txt）", res.Missing, res.Extra, res.Diff)
	})
	return nil
}

// parseOrigin 解析 "x y z"，支持 ~（相对「我们记下的位置」）
func (a *App) parseOrigin(raw string) ([3]int, error) {
	var out [3]int
	parts := strings.Fields(strings.ReplaceAll(raw, ",", " "))
	if len(parts) != 3 {
		return out, fmt.Errorf("坐标要三个数（或用 ~），收到：%q", raw)
	}
	p := a.knownPos()
	px, py, pz := p[0], p[1], p[2]
	if !a.hasKnownPos() && strings.Contains(raw, "~") {
		fmt.Println("  还没记录过位置：请先 /tp @s <x> <y> <z> 一次，或直接给绝对坐标")
	}
	fmt.Printf("  （~ 基准位置：%.2f %.2f %.2f）\n", px, py, pz)
	base := [3]float64{px, py, pz}
	for i, sp := range parts {
		if strings.HasPrefix(sp, "~") {
			d := 0.0
			if rest := strings.TrimPrefix(sp, "~"); rest != "" {
				v, err := strconv.ParseFloat(rest, 64)
				if err != nil {
					return out, fmt.Errorf("相对坐标 %q 解析失败: %w", sp, err)
				}
				d = v
			}
			out[i] = int(base[i]) + int(d)
			continue
		}
		v, err := strconv.ParseFloat(sp, 64)
		if err != nil {
			return out, fmt.Errorf("坐标 %q 不是数字", sp)
		}
		out[i] = int(v)
	}
	return out, nil
}

// cmdTestCheck 只做「合并导出 + 逐格校验」，不导入。
// 用途：三种建筑分几次导入（大文件容易被服务端踢），最后一次校验。
//
//	testcheck <x> <y> <z>
func (a *App) cmdTestCheck(args []string) error {
	// 第 4 个参数可选：schematic 的 X 偏移（默认 256）。
	// 用途：某份建筑被单独导到了别的位置时，仍能按它的真实落点去校验。
	schOff := 256
	if len(args) >= 4 {
		if v, e := strconv.Atoi(args[3]); e == nil {
			schOff = v
			args = args[:3]
		}
	}
	origin, err := a.parseOrigin(strings.Join(args, " "))
	if err != nil {
		return err
	}
	origin[0] &^= 15
	origin[2] &^= 15

	type sample struct {
		label string
		v     *building.Volume
		offX  int
		offZ  int
	}
	var samples []sample
	for _, s := range []struct {
		label string
		offX  int
		offZ  int
		write func() (string, error)
	}{
		{"mcworld（标准建筑）", 0, 0, assets.WriteSample5},
		{"bdx（小进地铁主城）", 144, 0, assets.WriteSubwayBDX},
		{"schematic（龙和烟花）", schOff, 0, assets.WriteDragonSchematic},
	} {
		p, err := s.write()
		if err != nil {
			return err
		}
		v, err := building.Open(p)
		if err != nil {
			return fmt.Errorf("%s 解析失败: %w", s.label, err)
		}
		samples = append(samples, sample{s.label, v, s.offX, s.offZ})
	}

	minX, minY, minZ := origin[0]+samples[0].offX, origin[1], origin[2]+samples[0].offZ
	maxX, maxY, maxZ := minX, minY, minZ
	for _, s := range samples {
		if e := origin[0] + s.offX + s.v.Width - 1; e > maxX {
			maxX = e
		}
		if e := origin[1] + s.v.Height - 1; e > maxY {
			maxY = e
		}
		if e := origin[2] + s.offZ + s.v.Length - 1; e > maxZ {
			maxZ = e
		}
	}
	fmt.Printf("  校验窗口 %dx%dx%d -> (%d,%d,%d)~(%d,%d,%d)\n",
		maxX-minX+1, maxY-minY+1, maxZ-minZ+1, minX, minY, minZ, maxX, maxY, maxZ)

	dir, err := os.MkdirTemp("", "nc-check-")
	if err != nil {
		return err
	}
	// 校验用的导出是中间产物，返回时清理
	defer os.RemoveAll(dir)
	name := "ncchk"
	if err := a.cmdExport([]string{name, strconv.Itoa(minX), strconv.Itoa(minY), strconv.Itoa(minZ),
		strconv.Itoa(maxX), strconv.Itoa(maxY), strconv.Itoa(maxZ), dir}); err != nil {
		return fmt.Errorf("导出失败: %w", err)
	}
	outPath := filepath.Join(dir, name+".mcworld")
	if _, err := os.Stat(outPath); err != nil {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if strings.HasSuffix(strings.ToLower(e.Name()), ".mcworld") {
				outPath = filepath.Join(dir, e.Name())
				break
			}
		}
	}
	ev, err := building.Open(outPath)
	if err != nil {
		return fmt.Errorf("打开导出文件失败: %w", err)
	}
	var srcs []struct {
		Label string
		V     *building.Volume
		OffX  int
		OffY  int
		OffZ  int
	}
	for _, s := range samples {
		srcs = append(srcs, struct {
			Label string
			V     *building.Volume
			OffX  int
			OffY  int
			OffZ  int
		}{s.label, s.v, origin[0] + s.offX, minY, origin[2] + s.offZ})
	}
	res := verifyExport(ev, minX, minY, minZ, srcs)
	fmt.Printf("  逐格校验：比对 %d 格\n    缺失 %d   多出 %d   不同 %d\n", res.Checked, res.Missing, res.Extra, res.Diff)
	if res.OK() {
		fmt.Println("\n  ok")
		return nil
	}
	logPath := filepath.Join(dir, "nctest-log.txt")
	var b strings.Builder
	fmt.Fprintf(&b, "testcheck 校验未通过\n缺失 %d  多出 %d  不同 %d  比对 %d 格\n\n", res.Missing, res.Extra, res.Diff, res.Checked)
	for _, line := range res.First {
		b.WriteString(line + "\n")
	}
	_ = os.WriteFile(logPath, []byte(b.String()), 0o644)
	return fmt.Errorf("校验未通过：缺失 %d / 多出 %d / 不同 %d（明细见 nctest-log.txt）", res.Missing, res.Extra, res.Diff)
}
