# Сторонние материалы

- **Флаги стран** (`frontend/src/fonts/TwemojiCountryFlags.woff2`): шрифт из [country-flag-emoji-polyfill](https://github.com/talkjs/country-flag-emoji-polyfill) (MIT, © 2022 TalkJS). Рисунки флагов — [Twemoji](https://github.com/twitter/twemoji), © Twitter и другие авторы, лицензия [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Изменений нет.
- **Шрифты**: [Golos Text](https://github.com/googlefonts/golos-text) (© 2019 The Golos Text Project Authors) и [JetBrains Mono](https://github.com/JetBrains/JetBrainsMono) (© 2020 The JetBrains Mono Project Authors), лицензия [SIL OFL 1.1](https://openfontlicense.org/). Изменений нет.
- **Карта «Земля»** (`frontend/public/earth/`):
  - Огни городов: VIIRS за 2024 год, Earth Observation Group (Colorado School of Mines), подготовил T. Hengl, [10.5281/zenodo.17294744](https://doi.org/10.5281/zenodo.17294744), лицензия [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Изменения: уменьшены, перекрашены, разрезаны на части.
  - Высоты и глубины: NOAA NCEI, ETOPO 2022.
  - Берега и озёра, границы стран (`borders.bin`), названия стран и городов (`places.bin`), вид застройки по городам (`towns.bin`): [Natural Earth](https://www.naturalearthdata.com/), общественное достояние.
  - Светлота суши: NASA Earth Observatory. Рисунок песков, льдов, гор и застройки (`g_*.avif`, кроме полей, волн и деревьев: они нарисованы для проекта) и вид городов сверху (`fc/*.avif`): contains modified Copernicus Sentinel data 2022–2026, обработано (города: Париж, Мадрид, Берлин, Москва, Минск, Чикаго, Лос-Анджелес, Токио, Пекин, Каир, Мехико, Эр-Рияд, Нью-Йорк, Амстердам). снег: Landsat (USGS), общественное достояние. Планктон: NASA MODIS. Луна: NASA Scientific Visualization Studio.
  - Леса, поля и застройка городов (`ld/*.avif`, `ct/*.avif`, `m_2.avif`): © ESA WorldCover project 2021, contains modified Copernicus Sentinel data (2021) processed by ESA WorldCover consortium, CC BY 4.0, https://creativecommons.org/licenses/by/4.0/; уменьшено и сжато.
  - Дороги, улицы, реки и озёра (`ways.bin`, `st/*.bin`, `rv/*.bin`): © OpenStreetMap contributors, [Overture Maps Foundation](https://overturemaps.org/), упрощены и сжаты; эти файлы доступны на условиях Open Database License 1.0, https://www.openstreetmap.org/copyright.
  - Морской лёд: NSIDC, Sea Ice Index (G02135).
- **Знаки слоёв на карте** (`frontend/src/earth/signs.ts`): контуры из [Tabler Icons](https://github.com/tabler/tabler-icons), лицензия MIT.
