package main

import (
	"fmt"
	"log"
)

// Структура для хранения ссылки
type Link struct {
	Url     string `json:"link"` //Ссылка
	Checked bool   //Проверялась ли ссылка
	Status  string `json:"status"` //состояние ресурса
}

// Структура для отправки ответа пользователю
type Response struct {
	Links    map[string]string `json:"links"`     //Отчет по ссылкам
	LinksNum int               `json:"links_num"` //Номер ссылки в хранилище
}

// Структура для логирования
type Logger struct {
	Level   int    //Уровень лога
	Message string //Сообщение лога
}

// Функция для генерации сообщения
func (l *Logger) CreateMessage(message string, err error) {
	//Вывод информации без ошибки
	if err == nil {
		l.Message = fmt.Sprint(message)
		return
	}
	//Вывод информации с ошибкой и её описанием
	l.Message = fmt.Sprintf("%s: %s", message, err)
}

// Вывод Лога
func (l *Logger) WriteLog() {
	//Проверяем уровень лога и генерируем вывод
	switch l.Level {
	case 4:
		log.Fatal("[FATAL] " + l.Message)
	case 3:
		log.Println("[ERROR] " + l.Message)
	case 2:
		log.Println("[WARN] " + l.Message)
	case 1:
		log.Println("[INFO] " + l.Message)
	}
}
