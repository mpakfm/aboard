# Aboard на Пульсаре

Приватная версия на базе [leonidas1712/aboard v0.1.7](https://github.com/leonidas1712/aboard/tree/v0.1.7). История оригинала сохранена. Изменения серверной части находятся в server/internal/api, server/internal/board и зависимостях Go. Здесь хранятся исходники интерфейса RU/EN, мобильной вёрстки, PWA, входа по passkey, звука и Web Push.

## Сборка из корня репозитория

Нужны Go версии из go.mod, Node.js с npm, Python 3 и Bash в Linux.

```bash
(cd web && npm ci && npm run build)
go build -trimpath -ldflags="-s -w" -tags ui -o /tmp/aboard-pulsar ./server/cmd/aboard
go test -p 2 ./server/internal/{api,board,delivery,delivery/sqlitejournal}
bash pulsar/build-ui.sh
```

Скрипт сверяет SHA-256 исходного модуля 2lmx3cpepf8oy.js и запускает тест восстановления подписки. Если модуль уже собран, можно передать абсолютный путь к нему первым аргументом. Результат в pulsar/dist. Интерфейс рассчитан на отдельную раздачу через прокси с выбором ru.js или en.js для этого модуля и выдачей manifest.webmanifest. При обновлении upstream проверить имя модуля, селекторы и точки вставки до изменения контрольной суммы.

Для новой копии репозитория подключить оригинал один раз.

```bash
git remote add upstream https://github.com/leonidas1712/aboard.git
git remote set-url --push upstream DISABLED
git fetch upstream
```

Сборка не меняет сервер. Данные пользователей, профили, ключи, настройки действующих серверов и артефакты сборок остаются вне Git.
