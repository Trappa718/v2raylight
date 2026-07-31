package main

import (
	"bufio"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/*
var webFS embed.FS

// Конфигурация приложения
type AppConfig struct {
	V2RayPath string `json:"v2ray_path"`
	Port      int    `json:"port"`
	AutoStart bool   `json:"auto_start"`
	LogLevel  string `json:"log_level"`
}

// Профиль V2Ray
type Profile struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Config   json.RawMessage `json:"config"` // сырой JSON
	IsActive bool            `json:"is_active"`
}

// Хранилище данных
type Storage struct {
	Config   AppConfig `json:"config"`
	Profiles []Profile `json:"profiles"`
	mu       sync.Mutex
	filePath string
}

// Глобальные переменные
var (
	storage      *Storage
	v2rayCmd     *exec.Cmd
	v2rayMu      sync.Mutex
	v2rayLogs    []string
	logMu        sync.Mutex
	status       string = "stopped" // stopped, running, error
	statusMu     sync.Mutex
	activeTask   *exec.Cmd // для перезапуска
)

func main() {
	// Определяем путь к файлу хранилища
	homeDir, _ := os.UserHomeDir()
	appDir := filepath.Join(homeDir, "Library", "Application Support", "V2Light")
	os.MkdirAll(appDir, 0755)
	storePath := filepath.Join(appDir, "storage.json")

	// Загружаем или создаём хранилище
	storage = &Storage{filePath: storePath}
	if err := storage.load(); err != nil {
		log.Printf("Не удалось загрузить хранилище: %v, создаём новое", err)
		storage.initDefault()
		storage.save()
	}

	// Устанавливаем обработчики HTTP
	http.HandleFunc("/", serveIndex)
	http.HandleFunc("/api/profiles", handleProfiles)
	http.HandleFunc("/api/profile/", handleProfile)
	http.HandleFunc("/api/status", handleStatus)
	http.HandleFunc("/api/start", handleStart)
	http.HandleFunc("/api/stop", handleStop)
	http.HandleFunc("/api/logs", handleLogs)
	http.HandleFunc("/api/settings", handleSettings)
	http.HandleFunc("/api/subscription", handleSubscription)

	// Запускаем HTTP-сервер
	port := storage.Config.Port
	if port == 0 {
		port = 8080
	}
	addr := fmt.Sprintf(":%d", port)
	log.Printf("Запуск сервера на http://localhost%s", addr)

	go func() {
		if err := http.ListenAndServe(addr, nil); err != nil {
			log.Fatal(err)
		}
	}()

	// Открываем браузер
	time.Sleep(500 * time.Millisecond)
	openBrowser(fmt.Sprintf("http://localhost%s", addr))

	// Автозапуск V2Ray
	if storage.Config.AutoStart {
		if len(storage.Profiles) > 0 {
			// запускаем первый активный или первый в списке
			var activeProfile *Profile
			for i := range storage.Profiles {
				if storage.Profiles[i].IsActive {
					activeProfile = &storage.Profiles[i]
					break
				}
			}
			if activeProfile == nil && len(storage.Profiles) > 0 {
				activeProfile = &storage.Profiles[0]
				activeProfile.IsActive = true
				storage.save()
			}
			if activeProfile != nil {
				startV2Ray(activeProfile)
			}
		}
	}

	// Обработка сигналов завершения
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	<-sigChan
	log.Println("Получен сигнал завершения, останавливаем V2Ray...")
	stopV2Ray()
	log.Println("Приложение завершено")
}

// ----- Хранилище -----

func (s *Storage) initDefault() {
	s.Config = AppConfig{
		V2RayPath: "v2ray", // по умолчанию в PATH
		Port:      8080,
		AutoStart: false,
		LogLevel:  "info",
	}
	s.Profiles = []Profile{}
}

func (s *Storage) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, s)
}

func (s *Storage) save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.filePath, data, 0644)
}

// ----- Вспомогательные функции для профилей -----

func getProfileByID(id string) *Profile {
	for i := range storage.Profiles {
		if storage.Profiles[i].ID == id {
			return &storage.Profiles[i]
		}
	}
	return nil
}

func generateID() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

// ----- HTTP Обработчики -----

// Главная страница
func serveIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	// Встраиваем файлы из web/
	index, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "Страница не найдена", http.StatusInternalServerError)
		return
	}
	// Чтобы подгрузить css и js, используем http.FileServer с встроенной FS
	// Но проще отдать всё через один обработчик для статики, если они отдельно
	// У нас только index.html, css и js встроим прямо в html, чтобы упростить
	// Но для чистоты используем http.StripPrefix и http.FileServer
	// Я переделаю: встроим всё в index.html для простоты (одна страница)
	// Но для демонстрации лучше отдавать статику отдельно.
	// Перепишем: создадим файловую систему из embed и отдадим
	// Но в этом примере я сделаю всё в одном html через <style> и <script> внутри.
	// Чтобы не усложнять.
	// Возьмём содержимое web/index.html, style.css, script.js и объединим.
	// Но я оставлю как есть с отдельными файлами.
	// Используем http.FileServer для встроенных файлов.
	// Создаём подфайловую систему с корнем "web"
	subFS, err := fs.Sub(webFS, "web")
	if err != nil {
		http.Error(w, "Ошибка встраивания", http.StatusInternalServerError)
		return
	}
	http.FileServer(http.FS(subFS)).ServeHTTP(w, r)
}

// API: список профилей и добавление
func handleProfiles(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Возвращаем список профилей (без содержимого config, только имена и id)
		type shortProfile struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			IsActive bool   `json:"is_active"`
		}
		storage.mu.Lock()
		short := make([]shortProfile, len(storage.Profiles))
		for i, p := range storage.Profiles {
			short[i] = shortProfile{ID: p.ID, Name: p.Name, IsActive: p.IsActive}
		}
		storage.mu.Unlock()
		json.NewEncoder(w).Encode(short)

	case http.MethodPost:
		// Добавление нового профиля (ожидаем JSON с полями name, config)
		var req struct {
			Name   string          `json:"name"`
			Config json.RawMessage `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Неверный JSON", http.StatusBadRequest)
			return
		}
		if req.Name == "" {
			req.Name = "Без имени"
		}
		// Проверяем, что config валидный (хотя бы базово)
		if len(req.Config) == 0 || !json.Valid(req.Config) {
			http.Error(w, "Невалидный JSON конфигурации", http.StatusBadRequest)
			return
		}
		profile := Profile{
			ID:       generateID(),
			Name:     req.Name,
			Config:   req.Config,
			IsActive: false,
		}
		storage.mu.Lock()
		storage.Profiles = append(storage.Profiles, profile)
		storage.mu.Unlock()
		storage.save()
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(profile)

	default:
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
	}
}

// API: получение, обновление, удаление одного профиля
func handleProfile(w http.ResponseWriter, r *http.Request) {
	// Извлекаем ID из пути /api/profile/{id}
	pathParts := strings.Split(r.URL.Path, "/")
	if len(pathParts) < 4 {
		http.Error(w, "Не указан ID", http.StatusBadRequest)
		return
	}
	id := pathParts[3]

	storage.mu.Lock()
	defer storage.mu.Unlock()

	idx := -1
	for i, p := range storage.Profiles {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		http.Error(w, "Профиль не найден", http.StatusNotFound)
		return
	}

	switch r.Method {
	case http.MethodGet:
		json.NewEncoder(w).Encode(storage.Profiles[idx])

	case http.MethodPut:
		// Обновление: принимаем name и config (опционально)
		var req struct {
			Name   string          `json:"name"`
			Config json.RawMessage `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "Неверный JSON", http.StatusBadRequest)
			return
		}
		if req.Name != "" {
			storage.Profiles[idx].Name = req.Name
		}
		if len(req.Config) > 0 {
			if !json.Valid(req.Config) {
				http.Error(w, "Невалидный JSON", http.StatusBadRequest)
				return
			}
			storage.Profiles[idx].Config = req.Config
		}
		storage.save()
		json.NewEncoder(w).Encode(storage.Profiles[idx])

	case http.MethodDelete:
		// Удаляем
		// Если профиль активен, останавливаем V2Ray
		if storage.Profiles[idx].IsActive {
			stopV2Ray()
		}
		storage.Profiles = append(storage.Profiles[:idx], storage.Profiles[idx+1:]...)
		storage.save()
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
	}
}

// API: статус V2Ray
func handleStatus(w http.ResponseWriter, r *http.Request) {
	statusMu.Lock()
	defer statusMu.Unlock()
	// Получаем активный профиль
	active := getActiveProfile()
	var activeID string
	if active != nil {
		activeID = active.ID
	}
	resp := struct {
		Status    string `json:"status"`
		ActiveID  string `json:"active_id"`
	}{
		Status:    status,
		ActiveID:  activeID,
	}
	json.NewEncoder(w).Encode(resp)
}

// API: запуск V2Ray
func handleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ProfileID string `json:"profile_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Неверный JSON", http.StatusBadRequest)
		return
	}
	profile := getProfileByID(req.ProfileID)
	if profile == nil {
		http.Error(w, "Профиль не найден", http.StatusNotFound)
		return
	}
	// Деактивируем все, активируем выбранный
	storage.mu.Lock()
	for i := range storage.Profiles {
		storage.Profiles[i].IsActive = false
	}
	profile.IsActive = true
	storage.mu.Unlock()
	storage.save()

	startV2Ray(profile)
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "started"})
}

// API: остановка V2Ray
func handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
		return
	}
	stopV2Ray()
	// Снимаем активность
	storage.mu.Lock()
	for i := range storage.Profiles {
		storage.Profiles[i].IsActive = false
	}
	storage.mu.Unlock()
	storage.save()
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "stopped"})
}

// API: логи
func handleLogs(w http.ResponseWriter, r *http.Request) {
	logMu.Lock()
	defer logMu.Unlock()
	// Возвращаем последние 100 строк
	start := 0
	if len(v2rayLogs) > 100 {
		start = len(v2rayLogs) - 100
	}
	json.NewEncoder(w).Encode(v2rayLogs[start:])
}

// API: настройки приложения
func handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		json.NewEncoder(w).Encode(storage.Config)
	case http.MethodPost:
		var newCfg AppConfig
		if err := json.NewDecoder(r.Body).Decode(&newCfg); err != nil {
			http.Error(w, "Неверный JSON", http.StatusBadRequest)
			return
		}
		storage.mu.Lock()
		storage.Config = newCfg
		storage.mu.Unlock()
		storage.save()
		json.NewEncoder(w).Encode(storage.Config)
	default:
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
	}
}

// API: подписка (добавление множества профилей из URL)
func handleSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Метод не разрешён", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.URL == "" {
		http.Error(w, "Неверный запрос", http.StatusBadRequest)
		return
	}
	// Загружаем подписку (простая реализация: ожидаем список ссылок vmess:// и т.п.)
	// В реальности нужно парсить, но для простоты пока заглушка.
	// Пока просто вернём ошибку, если не реализовано.
	http.Error(w, "Функция подписок в разработке", http.StatusNotImplemented)
}

// ----- Управление V2Ray процессом -----

func getActiveProfile() *Profile {
	storage.mu.Lock()
	defer storage.mu.Unlock()
	for i := range storage.Profiles {
		if storage.Profiles[i].IsActive {
			return &storage.Profiles[i]
		}
	}
	return nil
}

func startV2Ray(profile *Profile) {
	v2rayMu.Lock()
	defer v2rayMu.Unlock()

	// Если уже запущен, остановим
	if v2rayCmd != nil && v2rayCmd.Process != nil {
		stopV2RayLocked()
	}

	// Путь к v2ray
	v2rayPath := storage.Config.V2RayPath
	if v2rayPath == "" {
		v2rayPath = "v2ray"
	}
	// Проверяем, существует ли файл
	if _, err := exec.LookPath(v2rayPath); err != nil {
		statusMu.Lock()
		status = "error"
		statusMu.Unlock()
		addLog("Ошибка: v2ray не найден по пути " + v2rayPath)
		return
	}

	// Создаём временный файл конфигурации
	tmpDir := os.TempDir()
	configFile := filepath.Join(tmpDir, fmt.Sprintf("v2ray_config_%d.json", time.Now().UnixNano()))
	if err := os.WriteFile(configFile, profile.Config, 0644); err != nil {
		statusMu.Lock()
		status = "error"
		statusMu.Unlock()
		addLog("Ошибка записи временного конфига: " + err.Error())
		return
	}

	cmd := exec.Command(v2rayPath, "-config", configFile)
	// Перенаправляем вывод
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		statusMu.Lock()
		status = "error"
		statusMu.Unlock()
		addLog("Ошибка создания stdout pipe: " + err.Error())
		return
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		statusMu.Lock()
		status = "error"
		statusMu.Unlock()
		addLog("Ошибка создания stderr pipe: " + err.Error())
		return
	}

	// Запускаем процесс
	if err := cmd.Start(); err != nil {
		statusMu.Lock()
		status = "error"
		statusMu.Unlock()
		addLog("Ошибка запуска V2Ray: " + err.Error())
		return
	}

	// Читаем вывод в горутинах
	go readLogs(stdout, "stdout")
	go readLogs(stderr, "stderr")

	// Сохраняем команду
	v2rayCmd = cmd
	statusMu.Lock()
	status = "running"
	statusMu.Unlock()
	addLog("V2Ray запущен с профилем " + profile.Name)

	// Горутина для отслеживания завершения процесса
	go func() {
		err := cmd.Wait()
		statusMu.Lock()
		if err != nil {
			status = "error"
			addLog("V2Ray завершился с ошибкой: " + err.Error())
		} else {
			status = "stopped"
			addLog("V2Ray остановлен")
		}
		statusMu.Unlock()
		v2rayMu.Lock()
		v2rayCmd = nil
		v2rayMu.Unlock()
		// Удаляем временный конфиг
		os.Remove(configFile)
	}()
}

func stopV2Ray() {
	v2rayMu.Lock()
	defer v2rayMu.Unlock()
	stopV2RayLocked()
}

func stopV2RayLocked() {
	if v2rayCmd != nil && v2rayCmd.Process != nil {
		// Пытаемся отправить SIGTERM
		if err := v2rayCmd.Process.Signal(syscall.SIGTERM); err != nil {
			addLog("Ошибка отправки SIGTERM: " + err.Error())
			// Если не вышло, убиваем
			if err := v2rayCmd.Process.Kill(); err != nil {
				addLog("Ошибка убийства процесса: " + err.Error())
			}
		}
		statusMu.Lock()
		status = "stopped"
		statusMu.Unlock()
		addLog("Остановка V2Ray...")
		// Ждём завершения (не блокируем)
		go func() {
			v2rayCmd.Wait()
			v2rayMu.Lock()
			v2rayCmd = nil
			v2rayMu.Unlock()
		}()
	}
}

func readLogs(pipe io.ReadCloser, name string) {
	scanner := bufio.NewScanner(pipe)
	for scanner.Scan() {
		line := scanner.Text()
		addLog(line)
	}
}

func addLog(msg string) {
	logMu.Lock()
	defer logMu.Unlock()
	v2rayLogs = append(v2rayLogs, time.Now().Format("15:04:05")+" "+msg)
	// Ограничим размер лога
	if len(v2rayLogs) > 1000 {
		v2rayLogs = v2rayLogs[len(v2rayLogs)-1000:]
	}
}

// ----- Вспомогательные функции -----

func openBrowser(url string) {
	cmd := exec.Command("open", url)
	cmd.Start()
}
