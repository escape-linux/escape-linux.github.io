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

	createSymlinks()

	autoYes := flag.Bool("y", false, "Auto-confirm")
	rootDir := flag.String("root", "/", "Root directory")
	flag.Parse()

	args := flag.Args()

	switch invokedAs {
	case "esc-install":
		if len(args) == 0 {
			fmt.Println("Error: Specify package name")
			os.Exit(1)
		}
		handleInstall(args[0], *rootDir, *autoYes, false)
	case "esc-reinstall":
		if len(args) == 0 {
			fmt.Println("Error: Specify package name")
			os.Exit(1)
		}
		handleInstall(args[0], *rootDir, *autoYes, true)
	case "esc-uninstall":
		if len(args) == 0 {
			fmt.Println("Error: Specify package name")
			os.Exit(1)
		}
		uninstallPkg(args[0], *rootDir, *autoYes)
	case "esc-list":
		listPackages(*rootDir)
	case "esc-search":
		if len(args) == 0 {
			fmt.Println("Error: Specify search query")
			os.Exit(1)
		}
		searchPackages(args[0], *rootDir)
	default:
		fmt.Println("Usage: esc-install, esc-uninstall, esc-reinstall, esc-list, esc-search")
		os.Exit(1)
	}
}

func createSymlinks() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	baseDir := filepath.Dir(exePath)
	links := []string{"esc-install", "esc-uninstall", "esc-reinstall", "esc-list", "esc-search"}
	for _, link := range links {
		linkPath := filepath.Join(baseDir, link)
		if _, err := os.Stat(linkPath); os.IsNotExist(err) {
			os.Symlink("esc", linkPath)
		}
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
	return ans == "y" || ans == "yes"
}

func getRepoURL(root string) string {
	confPath := filepath.Join(root, repoConf)
	data, err := os.ReadFile(confPath)
	if err != nil {
		fmt.Printf("Error: Config not found %s\n", confPath)
		os.Exit(1)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return strings.TrimRight(line, "/")
		}
	}
	fmt.Println("Error: URL not specified in repos.conf")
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
		if !confirm(fmt.Sprintf("Install local file %s?", filepath.Base(target)), autoYes) {
			return
		}
		installArchive(target, root, isReinstall)
		return
	}

	if !isReinstall && isInstalled(target, root) {
		fmt.Printf("Package %s is already installed.\n", target)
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
			fmt.Printf("Package '%s' not found in repository (%v)\n", name, err)
			os.Exit(1)
		}
		metaCache[name] = info

		for _, dep := range info.Depends {
			if !isInstalled(dep, root) {
				resolve(dep)
			}
		}

		if isReinstall || !isInstalled(name, root) {
			queue = append(queue, name)
		}
	}

	resolve(target)

	if len(queue) == 0 {
		fmt.Printf("Package %s is already installed.\n", target)
		return
	}

	if !confirm(fmt.Sprintf("Packages to install: %s. Continue?", strings.Join(queue, ", ")), autoYes) {
		fmt.Println("Cancelled.")
		return
	}

	for _, pkgName := range queue {
		info := metaCache[pkgName]
		pkgCacheFile := filepath.Join(localCache, info.File)
		pkgDownloadURL := fmt.Sprintf("%s/%s", packagesURL, info.File)

		fmt.Printf("Downloading %s (%s)...\n", pkgName, info.Version)
		if err := downloadFile(pkgDownloadURL, pkgCacheFile); err != nil {
			fmt.Printf("Download error: %v\n", err)
			os.Exit(1)
		}

		if !verifySha256(pkgCacheFile, info.Sha256) {
			fmt.Printf("ERROR: SHA256 mismatch for %s!\n", info.File)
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
		fmt.Printf("Zstd start error: %v\n", err)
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
		fmt.Println("Error: .ESCINFO file missing in package")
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

	fmt.Printf("Package %s (%s) installed successfully.\n", meta.Name, meta.Version)
}

func uninstallPkg(pkgName, root string, autoYes bool) {
	pkgDbPath := filepath.Join(root, dbDir, pkgName)
	data, err := os.ReadFile(filepath.Join(pkgDbPath, "files.txt"))
	if err != nil {
		fmt.Printf("Package '%s' is not installed.\n", pkgName)
		os.Exit(1)
	}

	if !confirm(fmt.Sprintf("Uninstall package %s?", pkgName), autoYes) {
		fmt.Println("Cancelled.")
		return
	}

	var meta PkgMeta
	metaData, _ := os.ReadFile(filepath.Join(pkgDbPath, "meta.json"))
	json.Unmarshal(metaData, &meta)

	files := strings.Split(strings.TrimSpace(string(data)), "\n")
	for i := len(files) - 1; i >= 0; i-- {
		if files[i] != "" {
			os.Remove(filepath.Join(root, files[i]))
		}
	}

	if meta.Version != "" {
		cacheFile := filepath.Join(root, cacheDir, fmt.Sprintf("%s-%s.esc.tar.zst", pkgName, meta.Version))
		os.Remove(cacheFile)
	}

	os.RemoveAll(pkgDbPath)
	fmt.Printf("Package %s uninstalled.\n", pkgName)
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

func fetchIndex(root string) map[string]string {
	repoURL := getRepoURL(root)
	indexURL := fmt.Sprintf("%s/packages/index.json", repoURL)
	var index map[string]string
	err := fetchJSON(indexURL, &index)
	if err != nil {
		fmt.Printf("Failed to load index: %v\n", err)
		os.Exit(1)
	}
	return index
}

func listPackages(root string) {
	index := fetchIndex(root)
	fmt.Println("Available packages in repository:")
	for name, version := range index {
		fmt.Printf("  %s (%s)\n", name, version)
	}
}

func searchPackages(query string, root string) {
	index := fetchIndex(root)
	fmt.Printf("Search results for '%s':\n", query)
	found := false
	for name, version := range index {
		if strings.Contains(strings.ToLower(name), strings.ToLower(query)) {
			fmt.Printf("  %s (%s)\n", name, version)
			found = true
		}
	}
	if !found {
		fmt.Println("  No packages found.")
	}
}
