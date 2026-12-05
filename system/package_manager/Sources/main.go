package main

import (
	"archive/tar"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	dbDir    = "/var/lib/esc/db"
	cacheDir = "/var/cache/esc"
	repoConf = "/etc/esc/repos.conf"
)

type PkgMeta struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Depends []string `json:"depends"`
}

type RemotePkgInfo struct {
	Version string   `json:"version"`
	File    string   `json:"file"`
	Sha256  string   `json:"sha256"`
	Depends []string `json:"depends"`
}

func main() {
	invokedAs := filepath.Base(os.Args[0])

	autoYes := flag.Bool("y", false, "Без подтверждения")
	rootDir := flag.String("root", "/", "Корневая директория")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Printf("Использование: %s [-y] [--root=/путь] <пакет>\n", invokedAs)
		os.Exit(1)
	}
	target := args[0]

	switch invokedAs {
	case "esc-install":
		handleInstall(target, *rootDir, *autoYes, false)
	case "esc-reinstall":
		handleInstall(target, *rootDir, *autoYes, true)
	case "esc-uninstall":
		uninstallPkg(target, *rootDir, *autoYes)
	default:
		fmt.Println("Используйте команды: esc-install, esc-reinstall, esc-uninstall")
		os.Exit(1)
	}
}

func confirm(prompt string, autoYes bool) bool {
	if autoYes {
		return true
	}
	fmt.Printf("%s [y/N]: ", prompt)
	reader := bufio.NewReader(os.Stdin)
	ans, _ := reader.ReadString('\n')
	ans = strings.TrimSpace(strings.ToLower(ans))
	return ans == "y" || ans == "yes" || ans == "д"
}

func getRepoURL(root string) string {
	confPath := filepath.Join(root, repoConf)
	data, err := os.ReadFile(confPath)
	if err != nil {
		fmt.Printf("Ошибка: не найден конфиг %s\n", confPath)
		os.Exit(1)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return strings.TrimRight(line, "/")
		}
	}
	fmt.Println("Ошибка: в repos.conf не указан URL")
	os.Exit(1)
	return ""
}

func fetchJSON(url string, target interface{}) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s (%s)", resp.Status, url)
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func downloadFile(url, destPath string) error {
	os.MkdirAll(filepath.Dir(destPath), 0755)
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s (%s)", resp.Status, url)
	}

	out, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, resp.Body)
	return err
}

func verifySha256(filePath, expectedHash string) bool {
	if expectedHash == "" {
		return true
	}
	f, err := os.Open(filePath)
	if err != nil {
		return false
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedHash)
}

func isInstalled(pkgName, root string) bool {
	_, err := os.Stat(filepath.Join(root, dbDir, pkgName, "meta.json"))
	return err == nil
}

func handleInstall(target, root string, autoYes, isReinstall bool) {
	if strings.HasSuffix(target, ".esc.tar.zst") {
		if !confirm(fmt.Sprintf("Установить локальный файл %s?", filepath.Base(target)), autoYes) {
			return
		}
		installArchive(target, root, isReinstall)
		return
	}

	packagesURL := getRepoURL(root) + "/packages"
	localCache := filepath.Join(root, cacheDir)

	metaCache := make(map[string]RemotePkgInfo)
	var queue []string
	visited := make(map[string]bool)

	var resolve func(name string)
	resolve = func(name string) {
		if visited[name] {
			return
		}
		visited[name] = true

		var info RemotePkgInfo
		metaURL := fmt.Sprintf("%s/%s.json", packagesURL, name)
		if err := fetchJSON(metaURL, &info); err != nil {
			fmt.Printf("Пакет '%s' не найден в репозитории (%v)\n", name, err)
			os.Exit(1)
		}
		metaCache[name] = info

		for _, dep := range info.Depends {
			if !isInstalled(dep, root) {
				resolve(dep)
			}
		}

		if name == target || !isInstalled(name, root) {
			queue = append(queue, name)
		}
	}

	resolve(target)

	if len(queue) == 0 {
		fmt.Printf("Пакет %s уже установлен.\n", target)
		return
	}

	if !confirm(fmt.Sprintf("Будут установлены: %s. Продолжить?", strings.Join(queue, ", ")), autoYes) {
		fmt.Println("Отменено.")
		return
	}

	for _, pkgName := range queue {
		info := metaCache[pkgName]
		pkgCacheFile := filepath.Join(localCache, info.File)
		pkgDownloadURL := fmt.Sprintf("%s/%s", packagesURL, info.File)

		fmt.Printf("Скачивание %s (%s)...\n", pkgName, info.Version)
		if err := downloadFile(pkgDownloadURL, pkgCacheFile); err != nil {
			fmt.Printf("Ошибка загрузки: %v\n", err)
			os.Exit(1)
		}

		if !verifySha256(pkgCacheFile, info.Sha256) {
			fmt.Printf("ОШИБКА: не совпадает SHA256 для %s!\n", info.File)
			os.Remove(pkgCacheFile)
			os.Exit(1)
		}

		installArchive(pkgCacheFile, root, isReinstall || pkgName == target)
	}
}

func installArchive(pkgPath, root string, isReinstall bool) {
	cmd := exec.Command("zstd", "-dc", pkgPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		panic(err)
	}
	if err := cmd.Start(); err != nil {
		fmt.Printf("Ошибка запуска zstd: %v\n", err)
		os.Exit(1)
	}

	tr := tar.NewReader(stdout)
	var meta PkgMeta
	var installedFiles []string

	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			panic(err)
		}

		if header.Name == ".ESCINFO" || header.Name == "./.ESCINFO" {
			data, _ := io.ReadAll(tr)
			json.Unmarshal(data, &meta)
			continue
		}

		cleanName := strings.TrimPrefix(header.Name, "./")
		if cleanName == "" || cleanName == "." {
			continue
		}

		destPath := filepath.Join(root, cleanName)

		switch header.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(destPath, os.FileMode(header.Mode))
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(destPath), 0755)
			tmpPath := destPath + ".esc_tmp"
			outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(header.Mode))
			if err != nil {
				panic(err)
			}
			io.Copy(outFile, tr)
			outFile.Close()
			os.Rename(tmpPath, destPath)

			installedFiles = append(installedFiles, "/"+cleanName)
		case tar.TypeSymlink:
			os.Remove(destPath)
			os.Symlink(header.Linkname, destPath)
			installedFiles = append(installedFiles, "/"+cleanName)
		}
	}
	cmd.Wait()

	if meta.Name == "" {
		fmt.Println("Ошибка: в пакете нет файла .ESCINFO")
		os.Exit(1)
	}

	if isReinstall {
		cleanupOldFiles(meta.Name, root, installedFiles)
	}

	pkgDbPath := filepath.Join(root, dbDir, meta.Name)
	os.MkdirAll(pkgDbPath, 0755)

	metaBytes, _ := json.MarshalIndent(meta, "", "  ")
	os.WriteFile(filepath.Join(pkgDbPath, "meta.json"), metaBytes, 0644)
	os.WriteFile(filepath.Join(pkgDbPath, "files.txt"), []byte(strings.Join(installedFiles, "\n")), 0644)

	fmt.Printf("Пакет %s (%s) установлен.\n", meta.Name, meta.Version)
}

func uninstallPkg(pkgName, root string, autoYes bool) {
	pkgDbPath := filepath.Join(root, dbDir, pkgName)
	data, err := os.ReadFile(filepath.Join(pkgDbPath, "files.txt"))
	if err != nil {
		fmt.Printf("Пакет '%s' не установлен.\n", pkgName)
		os.Exit(1)
	}

	if !confirm(fmt.Sprintf("Удалить пакет %s?", pkgName), autoYes) {
		fmt.Println("Отменено.")
		return
	}

	files := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(files) - 1; i >= 0; i-- {
		if files[i] != "" {
			os.Remove(filepath.Join(root, files[i]))
		}
	}

	os.RemoveAll(pkgDbPath)
	fmt.Printf("Пакет %s удалён.\n", pkgName)
}

func cleanupOldFiles(pkgName, root string, newFiles []string) {
	oldData, err := os.ReadFile(filepath.Join(root, dbDir, pkgName, "files.txt"))
	if err != nil {
		return
	}
	newSet := make(map[string]bool)
	for _, f := range newFiles {
		newSet[f] = true
	}
	for _, oldFile := range strings.Split(string(oldData), "\n") {
		if oldFile != "" && !newSet[oldFile] {
			os.Remove(filepath.Join(root, oldFile))
		}
	}
}
