package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-pdf/fpdf"
)

// Структура сервера
type Server struct {
	InProgressLinks  map[int][]Link //Ссылки находящиеся в обработке
	CheckedLinksList map[int][]Link //Обработанные ссылки
	Client           http.Client    //Клиент для отправки запросов по ссылкам
	SignalChecker    chan os.Signal //Проверка состояние сервера включен/выключен
	Logger
}

// Конструктор сервера
func NewServer() *Server {
	var server Server

	//Инициализация полей
	server.CheckedLinksList = make(map[int][]Link)
	server.InProgressLinks = make(map[int][]Link)

	server.SignalChecker = make(chan os.Signal, 1)

	//Восстанавливаем данные из локальных .json файлов
	server.InProgressLinks = server.RestoreData("inprogress.json")
	server.CheckedLinksList = server.RestoreData("checked.json")

	//Запускаем горутину для проверки сигналов остановки программы
	go server.SetupSignalHandler()

	//Горутина для инициализации http клиента
	go server.NewClient()

	return &server
}

// Проверяем сигнал
func (s *Server) SetupSignalHandler() {
	signal.Notify(s.SignalChecker, os.Interrupt, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		//Если по каналу пришёл сигнал
		<-s.SignalChecker

		//Сохраняем состояние программы
		//Сохраняем в файлы обработанные и необработанные ссылки
		s.SaveLinkList("inprogress.json", s.InProgressLinks)
		s.SaveLinkList("checked.json", s.CheckedLinksList)

		//Закрываем клиент
		s.Client.CloseIdleConnections()

		//Останавливаем программу
		os.Exit(0)
	}()
}

// Запуск http сервера
func (s *Server) StartServer() {
	//Ручка для принятия ссылок
	http.HandleFunc("/link", s.LinkGetter)

	//Ручка для запроса на получение pdf-файла
	http.HandleFunc("/get-file", s.PDFSender)

	//Запускаем http сервер
	err := http.ListenAndServe(":8080", nil)
	if err != nil {
		s.Logger.Level = 4
		s.Logger.CreateMessage("Ошибка инициализации вебсервера", err)
		s.Logger.WriteLog()
		return
	}
}

// Инициализация клиета с таймаутом 10 секунд
func (s *Server) NewClient() {
	client := http.Client{Timeout: 10 * time.Second}
	s.Client = client
}

func (s *Server) AppendInLinksList(links []Link, numberInList int) {
	//Добавляем ссылки в список проверенных
	s.CheckedLinksList[numberInList] = links

	//Удаляем из списка находящихся в обработке
	delete(s.InProgressLinks, numberInList)
}

// Сериализация обработанных ссылок для передачи ответа пользователю
func (s *Server) MakeResponseLinks(links []Link, numberInList int) []byte {
	//Записываем номер ссылок в общем списке
	var response Response = Response{LinksNum: numberInList}

	//Инициализируем поле
	response.Links = make(map[string]string)

	//Записываем ссылки в виде ссылка:статус_ресурса
	for _, link := range links {
		response.Links[link.Url] = link.Status
	}

	//Сериализауем
	jsonResp, err := json.Marshal(response)
	if err != nil {
		s.Logger.Level = 2
		s.CreateMessage("Не удалось сериализовать ответ", err)
		return nil
	}

	return jsonResp
}

// Получаем набор ссылок для обработки
func (s *Server) GetLinks(links []Link) []Link {
	//создаём канал для передачи обработанной ссылки, размер канала определяется количеством ссылок
	ch := make(chan Link, len(links))
	var newLinks []Link

	for _, link := range links {
		//Запускаем в горутины проверку каждой ссылки и передаём канал
		go s.CheckLink(link, ch)
	}

	for range links {
		//Получаем обработанные ссылки и формируем новый срез
		newLinks = append(newLinks, <-ch)
	}

	return newLinks
}

// Проверка ссылок
func (s *Server) CheckLink(link Link, ch chan Link) {
	//Кидаем запрос по url, перед этим проверив нормализован ли он
	resp, err := s.Client.Head(s.NormalizeURL(link.Url))
	if err != nil {
		//если получена ошибка, значит ресурс недоступен
		//пишем об это, помечаем что ссылка проверена и передаем по каналу
		link.Status = "not available"
		link.Checked = true
		ch <- link
		return
	}

	//Проверяем код статуса если код статуса в переделах от 200 до 399 включительно, то ресурс доступен, иначе нет
	//сохраняем состояние ресурка
	if resp.StatusCode >= 200 && resp.StatusCode <= 399 {
		link.Status = "available"
	} else {
		link.Status = "not available"
	}
	//Помечаем что ссылка проверена и передаем по каналу
	link.Checked = true
	ch <- link
}

// Нормализация ссылки
func (s *Server) NormalizeURL(URL string) string {
	//Проверяем содержит ли ссылка http://, если нет — добавляем
	if !(strings.Contains(URL, "http://")) {
		URL = "http://" + URL
	}

	return URL
}

// Обработчик для получения ссылок от пользователя
func (s *Server) LinkGetter(w http.ResponseWriter, r *http.Request) {
	//Проверяем метод отправки
	if r.Method != http.MethodGet {
		w.Write([]byte("Метод не поддерживается данным адресом"))
		return
	}

	var (
		err     error
		request struct {
			URLs []string `json:"links"`
		}
		links             []Link
		numberInLinksList int
	)

	//Декодируем содежимое запроса
	if err = json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.Write([]byte("Данные не были получены"))
		s.Logger.Level = 1
		s.Logger.CreateMessage("Данные не были получены", err)
		return
	}

	//Пишем пользователю, что его данные в обработке
	go http.Error(w, "Данные обрабатываются...", http.StatusAccepted)

	//Создаем срез для хранения ссылок
	for _, link := range request.URLs {
		links = append(links, Link{Url: link, Checked: false, Status: "not available"})
	}

	//Получаем номер под которым будут хранится ссылки
	numberInLinksList = len(s.CheckedLinksList) + 1

	//Добавляем их под этим номером в список ссылок находящихся в проверке
	s.InProgressLinks[numberInLinksList] = links

	//Обрабатываем ссылки
	links = s.GetLinks(links)

	//Добавляем обработанные ссылки
	go s.AppendInLinksList(links, numberInLinksList)

	s.Logger.Level = 1
	s.Logger.CreateMessage(fmt.Sprint("Ссылки: ", links), nil)
	s.Logger.WriteLog()

	//Генерируем ответ для пользователя
	resp := s.MakeResponseLinks(links, numberInLinksList)

	w.Write(resp)
}

// Обработчик для отправки pdf-файла
func (s *Server) PDFSender(w http.ResponseWriter, r *http.Request) {
	//Проверка метода
	if r.Method != http.MethodPost {
		w.Write([]byte("Метод не поддерживается данным адресом"))
		return
	}

	var (
		req struct {
			Nums []int `json:"links_list"`
		}
		err error
	)

	//Декодируем содержимое запроса
	if err = json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Write([]byte("Данные не были получены"))
		s.Logger.Level = 1
		s.Logger.CreateMessage("Данные не были получены", err)
		return
	}

	//генерируем pdf-файл
	file := s.MakeFile(req.Nums)
	if file == nil {
		s.Logger.Level = 1
		s.Logger.CreateMessage("Не удалось создать PDF файл", err)
		s.Logger.WriteLog()
		http.Error(w, "Ошибка создания PDF", http.StatusInternalServerError)
		return
	}

	//генерируем название файла вида linksДатаИВремяБезРазделителей.pdf
	filename := "links" + time.Now().Format("20060102150405") + ".pdf"

	//временно создаём локально файл для отправки
	err = file.OutputFileAndClose(filename)
	if err != nil {
		s.Logger.Level = 1
		s.Logger.CreateMessage("Не удалось создать PDF файл", err)
		s.Logger.WriteLog()
		http.Error(w, "Ошибка создания PDF", http.StatusInternalServerError)
		return
	}
	defer os.Remove(filename) // Удаляем временный файл после отправки

	// Отправляем файл
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s", filename))
	http.ServeFile(w, r, filename)
}

// Генерация pdf-файла
func (s *Server) MakeFile(nums []int) *fpdf.Fpdf {
	var (
		//Выставляем настройки для файла
		newPDF           = fpdf.New(fpdf.OrientationPortrait, fpdf.UnitPoint, fpdf.PageSizeA4, "")
		responsesChannel = make(chan Response, len(nums))
		data             Response
		jsonData         []byte
		err              error
	)

	newPDF.SetFont("Courier", "", 14)
	newPDF.AddPage()
	newPDF.SetTextColor(0, 0, 0)

	for _, i := range nums {
		//Проверяем существуют ли ссылки под данным номером
		if _, ok := s.CheckedLinksList[i]; !ok {
			continue
		}
		//Если существуют запускаем обработчик в горутине
		go MakeResponse(s.CheckedLinksList[i], i, responsesChannel)
	}

	for range nums {
		//Получаем из горутины данные и сериализуем их
		data = <-responsesChannel
		jsonData, err = json.Marshal(data)
		if err != nil {
			continue
		}
		//Добавляем в файл данные и отступ 5 мм после них
		newPDF.MultiCell(0, 10, string(jsonData), "", "", false)
		newPDF.Ln(5)
	}

	return newPDF
}

// Генератор блока данных для pdf-файла
func MakeResponse(links []Link, numberInList int, ch chan Response) {
	//Устанавливаем номер из общего списка
	var response Response = Response{LinksNum: numberInList}

	response.Links = map[string]string{}

	//Добавляем каждую ссылку в блок
	for _, link := range links {
		response.Links[link.Url] = link.Status
	}

	//Передаём по каналу
	ch <- response
}

// Сохранение ссылок после попытки отключить программу
func (s *Server) SaveLinkList(filename string, LinksList map[int][]Link) {
	//Сериализуем данные
	jsonLinks, err := json.Marshal(LinksList)
	if err != nil {
		s.Logger.Level = 3
		s.Logger.CreateMessage("Не удалось сериализовать данные для сохранения", err)
		return
	}

	//Создаем файл
	file, err := os.Create(filename)
	if err != nil {
		s.Logger.Level = 3
		s.Logger.CreateMessage("Не удалось создать файл для сохрания данных", err)
		return
	}
	defer file.Close()

	//Пишем все данные в файл
	file.Write(jsonLinks)
}

// Восстановление данных после перезапуска
func (s *Server) RestoreData(filename string) map[int][]Link {
	var (
		file      *os.File
		err       error
		buf       []byte = make([]byte, 1024)
		n         int
		jsonData  []byte
		LinksList = make(map[int][]Link)
	)

	//Открываем файл
	file, err = os.Open(filename)
	if err != nil {
		s.Logger.Level = 3
		s.Logger.CreateMessage("Не удалось открыть файл с ссылками", err)
		s.Logger.WriteLog()
		return LinksList
	}
	defer file.Close()

	//Читаем данные из файла
	n, _ = file.Read(buf)

	jsonData = buf[:n]

	//Десериализуем данные в переменную
	err = json.Unmarshal(jsonData, &LinksList)
	if err != nil {
		s.Logger.Level = 3
		s.Logger.CreateMessage("Не удалось десериализовать данные", err)
		s.Logger.WriteLog()
		return LinksList
	}

	//Возвращаем готовые данные
	return LinksList
}

func main() {
	var server = NewServer()

	server.Logger.Level = 1
	server.Logger.CreateMessage("Инициализация завершена", nil)
	server.Logger.WriteLog()

	server.Logger.CreateMessage("Запускаем сервер...", nil)
	server.Logger.WriteLog()

	server.StartServer()
}
