# Smart Archive

Переносимая утилита для просмотра, проверки и распаковки ZIP-архивов на Windows x64. Приложение открывает окно выбора файла, показывает его содержимое и распаковывает рядом в новую папку, не перезаписывая существующие файлы.

## Скачать и запустить

1. Скачайте [Smart Archive 0.2 Portable для Windows x64](https://github.com/make-smart-products/smart-archive/releases/tag/v0.2.0).
2. Распакуйте ZIP и запустите **Smart Archive.exe**.
3. Нажмите **Открыть ZIP**, затем **Проверить ZIP** или **Распаковать рядом**. При повторной распаковке у новой папки появляется номер.

Установщик, Go и Node.js для запуска не нужны. Нужен [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/). Принимаются ZIP без пароля; 7z, RAR и ZIP с паролем не поддерживаются. Корректное отображение имён в старых ZIP с локальными кодировками не гарантируется.

Проверка ZIP обнаруживает повреждения, но не проверяет файлы на вредоносное содержимое. Не запускайте программы из неизвестных архивов.

## Сборка из исходников

На Windows x64 установите Go 1.26 или новее. Для запуска Wails также нужен WebView2. В проекте два модуля: корень содержит CLI 0.1, а **wails-ui/** — окно 0.2 с вшитым интерфейсом. Node.js при сборке не используется.

Из корня репозитория:

~~~powershell
go test ./...
go vet ./...
go build -trimpath -o smartarchive.exe ./cmd/smartarchive

Set-Location wails-ui
go test ./...
go vet ./...
go build -trimpath -tags production -ldflags "-s -w -H windowsgui" -o "Smart Archive.exe" .
~~~

CLI поддерживает команды **create**, **list**, **test** и **extract**. Запустите **smartarchive.exe --help** для синтаксиса.

Условия сторонних зависимостей поставляются с бинарным архивом. Отдельная лицензия на исходники Smart Archive не заявлена.
