# MRSmith

Своя панель для rule-providers [mihomo](https://github.com/MetaCubeX/mihomo): собирает списки доменов и IP из ссылок и файлов, убирает дубли и раздаёт результат по ссылкам вашего домена в форматах MRS, YAML, TXT и LIST. Плюс хранилище файлов и зеркало для программ с GitHub.

Один бинарник на Go со встроенным интерфейсом, образ distroless, работает без root.

![Обзор панели MRSmith](docs/screenshot.png)

## Что умеет

- **Наборы правил.** Источники: ссылки и файлы. Читает MRS, YAML, текст mihomo, LIST, hosts, AdBlock, dnsmasq, v2fly. Склеивает источники без дублей, убирает перекрытые домены и сети, хранит ваши ручные правки. Обновляет по расписанию, повторяет попытку при ошибке, показывает, что добавилось и пропало. Ссылки: `https://ваш-домен/r/<имя>.mrs|yaml|txt|list`, можно по токену.
- **Каталог MetaCubeX.** В форме набора можно выбрать готовые списки [meta-rules-dat](https://github.com/MetaCubeX/meta-rules-dat): сайты сервисов, сети стран и сервисов, все сети любой AS (поиск по номеру или названию).
- **Сведения об IP.** Рядом с каждой сетью видно владельца (AS), страну и город, на странице набора есть сводка «кому принадлежат сети». Данные: бесплатные базы [DB-IP Lite](https://db-ip.com) (CC BY 4.0), по желанию ещё GeoLite2 от [MaxMind](https://www.maxmind.com) и владельцы по маршрутам BGP из [ip-location-db](https://github.com/sapics/ip-location-db). Панель скачивает их сама, без ключей, адреса никуда не отправляются.
- **Аудит.** Ищет пересечения между всеми наборами и файлами и убирает лишнее в один клик. В поиске «Где встречается» лишнее правило убирается кнопкой рядом с ним, а из широкой сети можно вырезать один адрес. Для IP показывает владельца и страну.
- **Конвертер.** Разово переводит файл, ссылку или текст в любой формат.
- **Хранилище.** Бакеты с папками, перетаскивание файлов, предпросмотр, прямые ссылки `https://ваш-домен/f/<бакет>/<путь>`. Текстовые файлы (svg, css, json, yaml, txt и др.) можно править прямо в панели.
- **Зеркало.** Вставьте ссылку на `manifest.json`, на файл или на страницу релизов проекта на GitHub, и панель скачает файлы к себе, даст ссылку со своего сервера и будет забирать новые версии. Ссылки вида `…/f/mirror/<папка>/latest/<файл>` не меняются с выходом версий. В копию манифеста можно добавить свои поля, например `minVersion`.
- **Менеджер серверов.** Вторая часть панели, для своих серверов (нод). Агент ставится одной командой, которую выдаёт панель, сам подключается к ней по HTTPS (порты на ноде открывать не нужно) и присылает CPU, память, диск, трафик, пакеты в секунду, соединения и SYN cookies (графики за час и сутки), сводки логов Xray (кто, откуда и куда ходил, поиск по сайту, клиенту и IP, предупреждение о подключениях к российским адресам), алерты и баны CrowdSec и данные nftables-защиты (баны за скан и перебор SSH, попадания по блок-листам, отбитые пакеты) со всех нод. Защита нод тоже ставится из панели: таблица nftables (анти-скан, перебор SSH, флуд, баны) с сейф-таймером, блок-листы, которые панель скачивает и раздаёт сама, и CrowdSec с блокировкой только на SSH. Панель замечает атаки на ноды и пишет о них в Telegram, а вкладка «Проверка» показывает доступность сайтов, скорость и регион IP. Там же настройка сервера: оптимизация сети и ядра, отключение IPv6, укрепление SSH, смена порта и свой ключ, автообновления безопасности — с откатом. Обновления пакетов видны списком, важные для безопасности выделены, ставятся из панели. Всё это видно на карте мира: дуги от атакующих, блок-листов и клиентов к нодам, новые события пролетают вспышкой. Сертификаты Let's Encrypt через DNS (Cloudflare, Gcore, Bunny.net, Timeweb Cloud, Reg.ru, Beget), с автопродлением и раздачей на ноды: агент кладёт файлы и перезагружает nginx, а при ошибке возвращает прежний сертификат. Агенту нужен путь `https://ваш-домен/agent/`: если прокси пропускает только отдельные пути, добавьте его.
- **Загрузки.** Кто, когда и какие файлы скачивал по ссылкам.
- **Бэкапы.** По кнопке или по расписанию, с отправкой в Telegram и переездом на другой домен.
- **Telegram.** Сообщения об изменениях в наборах и об ошибках обновления.

## Установка

Нужен сервер с Docker. Панель слушает `127.0.0.1:8090`, HTTPS даёт ваш reverse proxy.

```bash
mkdir /opt/mrsmith && cd /opt/mrsmith
```

```bash
curl -o docker-compose.yml https://raw.githubusercontent.com/Rxxich/MRSmith/refs/heads/main/docker-compose.yml && curl -o .env https://raw.githubusercontent.com/Rxxich/MRSmith/refs/heads/main/.env.sample
```

Впишите в `.env` адрес панели `MRSMITH_PUBLIC_URL`, например `https://rules.example.com`, и запустите:

```bash
docker compose up -d
```

Логин и пароль панель создаёт сама при первом запуске:

```bash
docker compose logs mrsmith | grep -A4 "создан администратор"
```

## Reverse proxy

**Caddy** выпускает сертификат сам:

```caddy
rules.example.com {
	reverse_proxy 127.0.0.1:8090
}
```

**nginx:** готовый конфиг в [`examples/nginx.conf`](examples/nginx.conf). Прокси должен передавать `Host` и `X-Forwarded-Proto`, а для загрузки больших файлов нужен `client_max_body_size 110m`.

Открыть только нужные пути (`/r/`, `/f/`, `/agent/` и секретный путь панели из `MRSMITH_PANEL_PATH`), остальное — 404: [`examples/nginx-paths.conf`](examples/nginx-paths.conf).

**Рядом с Remnawave.** Посмотрите upstream в `nginx.conf` панели:
- `server remnawave:3000;`: возьмите compose из [`examples/remnawave/`](examples/remnawave/), он подключает MRSmith к сети `remnawave-network`. В nginx укажите `server mrsmith:8080;` (пример в [`examples/remnawave/nginx.conf`](examples/remnawave/nginx.conf)).
- `server 127.0.0.1:3000;` (nginx в `network_mode: host`): обычный compose, в nginx `server 127.0.0.1:8090;`.

После правки: `docker exec remnawave-nginx nginx -t && docker exec remnawave-nginx nginx -s reload`.

## Подключение в mihomo

На странице набора нажмите `</>` у формата, и панель покажет готовый блок:

```yaml
rule-providers:
  telegram-ip:
    type: http
    behavior: ipcidr
    format: mrs
    url: https://rules.example.com/r/telegram-ip.mrs
    interval: 21600
```

| Файл | format | Что внутри |
|------|--------|------------|
| `.mrs` | `mrs` | бинарный формат, только домены или только IP |
| `.yaml` | `yaml` | `payload:` со списком правил |
| `.txt` | `text` | `+.example.com`, `1.2.3.0/24` |
| `.list` | `text` | `DOMAIN-SUFFIX,example.com` (behavior `classical`) |

Домены: `example.com` — только сам домен, `+.example.com` — с поддоменами, `.example.com` — только поддомены, `*.example.com` — один уровень.

## Telegram

1. Создайте бота у [@BotFather](https://t.me/BotFather), узнайте свой ID у [@userinfobot](https://t.me/userinfobot) и нажмите «Запустить» в своём боте.
2. Добавьте в `.env` и перезапустите контейнер:

```env
TELEGRAM_TOKEN=123456789:AA...
ADMIN_ID=123456789
# TELEGRAM_PROXY=socks5h://user:password@proxy.example.com:1080
```

Изменения присылаются для наборов с включённым «Сообщать в Telegram». Сообщения об ошибках обновления включаются в «Настройки» → «GitHub и Telegram»: бот напишет, если набор не обновился и после повторов, и ещё раз, когда он заработает.

## Бэкапы

«Настройки» → «Бэкапы». В архив входят наборы, хранилище и ссылки зеркала. Не входят логин, сессии, журнал загрузок и файлы зеркала (их панель скачает заново). Архивы лежат в папке `backup` рядом с `docker-compose.yml`.

Перенос на новый сервер: установите панель, положите архив в `backup` (или загрузите в панели) и нажмите «Восстановить». Если домен другой, панель сама поменяет адрес в ссылках.

Ставили панель до 1.0.19? Скачайте `docker-compose.yml` заново (команда из установки, `.env` не трогайте) и выполните `docker compose up -d`.

## Настройки `.env`

| Переменная | По умолчанию | Что делает |
|------------|--------------|------------|
| `MRSMITH_PUBLIC_URL` | адрес из браузера | адрес панели для ссылок |
| `MRSMITH_PANEL_PATH` | `/` | секретный путь к панели, например `/k7x2-panel/` |
| `MRSMITH_MAX_UPLOAD_MB` | `100` | предел загружаемого файла |
| `MRSMITH_MAX_FETCH_MB` | `64` | предел источника по ссылке |
| `MRSMITH_FETCH_TIMEOUT` | `60s` | таймаут скачивания источника |
| `MRSMITH_GITHUB_PROXY` | — | SOCKS5 для GitHub: `socks5h://[логин:пароль@]хост:порт` |
| `MRSMITH_GITHUB_TOKEN` | — | токен GitHub для зеркала релизов: 5000 запросов в час вместо 60 |
| `TELEGRAM_TOKEN`, `ADMIN_ID` | — | бот и получатели (через запятую) |
| `TELEGRAM_PROXY` | — | SOCKS5 для Telegram |
| `MRSMITH_SESSION_TTL` / `MRSMITH_SESSION_IDLE` | `168h` / `24h` | длительность и простой сессии |
| `MRSMITH_TRUSTED_PROXIES` | частные сети | от кого принимать `X-Forwarded-*` |
| `MRSMITH_FETCH_ALLOW_CIDRS` | — | сети, которые можно скачивать вопреки защите от SSRF |
| `MRSMITH_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |

## Обслуживание

Обновить:

```bash
cd /opt/mrsmith && docker compose pull && docker compose up -d
```

Сбросить пароль:

```bash
docker compose stop mrsmith && docker compose run --rm mrsmith reset-password && docker compose start mrsmith
```

Сброс пароля заодно выключает вход по коду — на случай потерянного телефона.

## Безопасность

Пароли в argon2id, по желанию — вход с кодом из приложения (TOTP, только при входе, с резервными кодами; `reset-password` его снимает), вход ограничен по попыткам, сессии в `HttpOnly`/`SameSite=Strict` cookie. Строгий CSP, защита от CSRF и SSRF (проверка адреса после DNS). Файлы пользователей отдаются в песочнице. Контейнер distroless, `read_only`, без capabilities. CI гоняет тесты, `govulncheck` и `npm audit`.

## Разработка

Go 1.26+ и Node 24:

```bash
cd frontend && npm ci && npm run build
```

```bash
cd backend && go test ./...
```

Локально: `.env.local` с `MRSMITH_LISTEN=127.0.0.1:8080` и `MRSMITH_COOKIE_SECURE=false`, затем `scripts/dev.ps1` или `scripts/dev.sh`. Образ `ghcr.io/rxxich/mrsmith` собирается из тегов `v*`.
