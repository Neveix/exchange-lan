package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/template"
	"time"
	"uuid"

	"exchange-lan/src"
)

//go:embed res/index.html
var indexHTML []byte

//go:embed res/admin.html
var adminHTML []byte

func getExternalIP() (string, error) {
	intfs, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, intf := range intfs {
		addrs, err := intf.Addrs()
		if err != nil {
			return "", err
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil {
				continue // не IPv4
			}
			if ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4[0] == 192 && ip4[1] == 168 {
				return ip4.String(), nil
			}
		}
	}
	return "", errors.New("no 192.168.x.x address found")
}

type indexHTMLpageData struct {
	Text  string
	UUIDs []string
	Names []string
}

type adminHTMLpageData struct {
	Text      string
	UUIDs     []string
	Names     []string
	TextInbox []string
}

var (
	clientPageTmpl = template.Must(template.New("index").Parse(string(indexHTML)))
	adminPageTmpl  = template.Must(template.New("admin").Parse(string(adminHTML)))
)

func isLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return false
	}

	reqHost, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		reqHost = r.Host
	}
	reqHost = strings.Trim(reqHost, "[]")

	if reqHost == "localhost" || reqHost == "127.0.0.1" || reqHost == "::1" {
		return true
	}
	return false
}

func returnCss(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Content-Type", "text/css; charset=utf-8")
	content, err := os.ReadFile("res/style.css")
	if err != nil {
		panic(err)
	}
	_, err = w.Write(content)
	if err != nil {
		panic(err)
	}
}

type FileDescriptor struct {
	Path *string
	FH   *multipart.FileHeader
}

func getEmptyFileDescriptorError() error {
	return errors.New("empty FileDescriptor")
}

func (f FileDescriptor) GetFileName() (string, error) {
	if f.Path != nil {
		return filepath.Base(*f.Path), nil
	}
	if f.FH != nil {
		return f.FH.Filename, nil
	}
	return "", getEmptyFileDescriptorError()
}

func (f FileDescriptor) GetFileData() ([]byte, error) {
	if f.Path != nil {
		return os.ReadFile(*f.Path)
	}
	if f.FH != nil {
		src, err := f.FH.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(src)
		if err != nil {
			return nil, err
		}
		err = src.Close()
		if err != nil {
			return nil, err
		}
		return data, nil

	}
	return nil, getEmptyFileDescriptorError()
}

func getFileByUUID(filesMap map[string]FileDescriptor) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		uuid := r.PathValue("uuid")
		fd, ok := filesMap[uuid]
		if ok {
			filename, err := fd.GetFileName()
			if err != nil {
				panic(err)
			}
			data, err := fd.GetFileData()
			if err != nil {
				panic(err)
			}
			w.Header().Add("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", filename))
			_, err = w.Write(data)
			if err != nil {
				panic(err)
			}
		} else {
			w.WriteHeader(404)
			_, err := w.Write([]byte("No such file found"))
			if err != nil {
				panic(err)
			}
		}
	}
}

func adminShare(text *string, filesMap map[string]FileDescriptor) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLocalRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		// 32 << 20 = 32 MB в память, остальное — во временные файлы на диске
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "bad form: "+err.Error(), http.StatusBadRequest)
			return
		}
		*text = r.FormValue("text")

		files := r.MultipartForm.File["files"]
		for k := range filesMap {
			delete(filesMap, k)
		}

		for _, fh := range files {
			fileUUID := uuid.NewV4().String()
			filesMap[fileUUID] = FileDescriptor{
				FH: fh,
			}
		}
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
	}
}

func getAllKeys[K comparable, V any](mp map[K]V) []K {
	r := make([]K, len(mp))
	i := 0
	for k := range mp {
		r[i] = k
		i += 1
	}
	return r
}

func getFileNames(filesMap map[string]FileDescriptor) []string {
	names := make([]string, len(filesMap))
	i := 0
	for _, fd := range filesMap {
		fn, err := fd.GetFileName()
		if err != nil {
			panic(err)
		}
		names[i] = fn
		i += 1
	}
	return names
}

func getAdminForm(text *string, filesMap map[string]FileDescriptor, textInbox *[]string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLocalRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		UUIDS := getAllKeys(filesMap)
		names := getFileNames(filesMap)

		data := adminHTMLpageData{
			Text:      *text,
			UUIDs:     UUIDS,
			Names:     names,
			TextInbox: *textInbox,
		}
		err := adminPageTmpl.Execute(w, data)
		if err != nil {
			panic(err)
		}
	}
}

func getUserForm(text *string, filesMap map[string]FileDescriptor) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		UUIDS := getAllKeys(filesMap)
		names := getFileNames(filesMap)

		data := indexHTMLpageData{
			Text:  *text,
			UUIDs: UUIDS,
			Names: names,
		}
		err := clientPageTmpl.Execute(w, data)
		if err != nil {
			panic(err)
		}
	}
}

func getDownloadFolder() (string, error) {
	path := "out"
	err := os.MkdirAll(path, 0o700)
	if err != nil {
		return "", err
	}
	return path, nil
}

func getUserSubmit(textInbox *[]string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		err := r.ParseMultipartForm(32 << 20)
		if err != nil {
			panic(err)
		}
		inputText := r.MultipartForm.Value["data"]
		if len(inputText) > 0 && inputText[0] != "" {
			fmt.Printf("Text received:\n%s", inputText[0])
			*textInbox = append(*textInbox, inputText[0])
		}
		for _, fh := range r.MultipartForm.File["files"] {
			src, _ := fh.Open()
			downloadFolder, err := getDownloadFolder()
			if err != nil {
				panic(err)
			}
			path := filepath.Join(downloadFolder, filepath.Base(fh.Filename))
			dst, err := os.Create(path)
			if err != nil {
				panic(err)
			}
			_, _ = io.Copy(dst, src)
			_ = src.Close()
			_ = dst.Close()
			fmt.Printf("saved file as %s\n", path)
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func printServingInfo(port int) error {
	localAddr := net.JoinHostPort("0.0.0.0", strconv.Itoa(port))
	localURL := fmt.Sprintf("http://%s", localAddr)

	externalIp, err := getExternalIP()
	if err != nil {
		return err
	}
	externalAddr := net.JoinHostPort(externalIp, strconv.Itoa(port))
	externalURL := fmt.Sprintf("http://%s", externalAddr)

	fmt.Println("Serving at ", string(localURL), "\t", string(externalURL))
	err = http.ListenAndServe(localAddr, nil)
	fmt.Println(err.Error())
	return err
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default: // linux, bsd
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start() // не ждём завершения
}

func openFolder(relPath string) error {
	if info, err := os.Stat(relPath); err != nil || !info.IsDir() {
		return err
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", relPath)
	case "darwin":
		cmd = exec.Command("open", relPath)
	default: // linux, bsd
		cmd = exec.Command("xdg-open", relPath)
	}
	_ = cmd.Start() // не ждём завершения
	return nil
}

func openDownloadFolderHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isLocalRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	downloadFolder, err := getDownloadFolder()
	if err != nil {
		panic(err)
	}
	err = openFolder(downloadFolder)
	if err != nil {
		panic(err)
	}
}

func runServer(shareText string, paths []string, port int) error {
	text := &shareText
	filesMap := make(map[string]FileDescriptor, len(paths))
	textInbox := make([]string, 0)
	for _, path := range paths {
		fileUUID := uuid.NewV4().String()
		abspath, err := filepath.Abs(path)
		if err != nil {
			fmt.Printf("error in converting %s to absolute path: %s, skipping...\n", path, err)
			continue
		}
		filesMap[fileUUID] = FileDescriptor{
			Path: &abspath,
		}

	}

	http.HandleFunc("/{$}", getUserForm(text, filesMap))
	http.HandleFunc("/admin", getAdminForm(text, filesMap, &textInbox))
	http.HandleFunc("/admin/share", adminShare(text, filesMap))
	http.HandleFunc("/style.css", returnCss)
	http.HandleFunc("/file/{uuid}", getFileByUUID(filesMap))
	http.HandleFunc("/submit", getUserSubmit(&textInbox))
	http.HandleFunc("/admin/open-folder", openDownloadFolderHandler)

	err := printServingInfo(port)

	return err
}

func main() {
	args := src.ArgparserParse()

	go func() {
		time.Sleep(200 * time.Millisecond)
		openBrowser("http://127.0.0.1:8000/admin")
	}()

	err := runServer(*args.Text, args.Filenames, *args.Port)
	if err != nil {
		panic(err)
	}
}
