import { type Ref } from 'react'
import { count } from '../lib/format'
import type { MapSettings, MapVisual } from '../lib/types'
import { Segmented, Switch } from '../ui/core'
import { Colors, Line, TracerSelect, type View, ViewSwitch } from './MapSettings'
import { Sign } from './earthparts'

/** Settings of the cards: this browser's own. */
export interface NoteSettings {
  on: boolean
  hold: number
}

interface Props {
  ref?: Ref<HTMLElement>
  cfg: MapSettings
  visual: MapVisual
  save: (next: MapSettings) => void
  notes: NoteSettings
  onNotes: (n: NoteSettings) => void
  onView: (v: View) => void
  outMin: number
}

/** The settings of the map under the burger. */
export function EarthSettings({ ref, cfg, visual, save, notes, onNotes, onView, outMin }: Props) {
  const set = (patch: Partial<MapVisual>) => save({ ...cfg, visual: { ...visual, ...patch } })
  return (
    <section className="earth-menu glass" id="earth-menu" aria-label="Настройки карты" ref={ref}>
      <h2>Вид</h2>
      <div className="earth-set is-wide">
        <ViewSwitch view="earth" onView={onView} />
      </div>
      <h2>Тепловая карта</h2>
      <div className="earth-set">
        <Switch checked={visual.heat} onChange={(heat) => set({ heat })} label="Откуда приходили атаки" />
        {visual.heat && (
          <Line label="За сколько дней">
            <Segmented
              label="Тепловая карта за"
              value={String(visual.heatDays)}
              onChange={(v) => set({ heatDays: Number(v) as MapVisual['heatDays'] })}
              options={['1', '7', '30'].map((d) => ({ value: d, label: d }))}
            />
          </Line>
        )}
      </div>
      <h2>Уведомления</h2>
      <div className="earth-set">
        <Switch checked={notes.on} onChange={(on) => onNotes({ ...notes, on })} label="Показывать на карте" hint="в журнал попадают всегда" />
        {notes.on && (
          <Line label="Держать, секунд">
            <Segmented label="Держать карточку" value={String(notes.hold)} onChange={(v) => onNotes({ ...notes, hold: Number(v) })} options={['6', '12', '30'].map((d) => ({ value: d, label: d }))} />
          </Line>
        )}
      </div>
      <h2>Дуги</h2>
      <div className="earth-set">
        <Switch checked={visual.arcs} onChange={(arcs) => set({ arcs })} label="Бегущие огни" />
        {visual.arcs && (
          <>
            <TracerSelect brief label="Атаки" value={visual.tracer || 'comet'} onChange={(tracer) => set({ tracer })} />
            <TracerSelect brief label="Клиенты" value={visual.clientTracer || 'flow'} onChange={(clientTracer) => set({ clientTracer })} />
            <TracerSelect brief label="Исходящие" value={visual.outTracer || 'wave'} onChange={(outTracer) => set({ outTracer })} />
          </>
        )}
        <Line label="Яркость">
          <Segmented
            label="Яркость дуг"
            value={String(visual.glow)}
            onChange={(v) => set({ glow: Number(v) })}
            options={[
              { value: '60', label: 'тише' },
              { value: '100', label: 'обычно' },
              { value: '140', label: 'ярче' },
            ]}
          />
        </Line>
      </div>
      <h2>Цвета</h2>
      <div className="earth-set">
        <Colors visual={visual} onChange={(colors) => set({ colors })} swatch={(k) => <Sign kind={k} />} />
      </div>
      <h2>Земля</h2>
      <div className="earth-set">
        <Switch checked={visual.spin} onChange={(spin) => set({ spin })} label="Вращение" />
        {visual.spin && (
          <Line label="Скорость">
            <Segmented
              label="Скорость вращения"
              value={String(visual.spinSpeed)}
              onChange={(v) => set({ spinSpeed: Number(v) as MapVisual['spinSpeed'] })}
              options={[
                { value: '1', label: 'тихо' },
                { value: '2', label: 'обычно' },
                { value: '3', label: 'быстро' },
              ]}
            />
          </Line>
        )}
        <Switch checked={!!visual.landColor} onChange={(landColor) => set({ landColor })} label="Цветной режим Земли" hint="суша, океан и льды в настоящих цветах" />
        <Switch checked={!!visual.borders} onChange={(borders) => set({ borders })} label="Границы стран" hint="пунктиром те, о которых спорят" />
        <Switch checked={!!visual.countries} onChange={(countries) => set({ countries })} label="Названия стран" />
        <Switch checked={!!visual.cities} onChange={(cities) => set({ cities })} label="Названия городов" hint="чем ближе, тем их больше" />
        <Switch checked={visual.economy} onChange={(economy) => set({ economy })} label="Режим экономии" hint="без погоды, сияния, Луны и МКС" />
      </div>
      <details>
        <summary>Как читать карту</summary>
        <p>Точка: место, откуда идут адреса. Оно приблизительное, по базе адресов. Вблизи на точке виден знак её слоя.</p>
        <p>Дуга с огнями: то, что происходит сейчас. Чем давнее последнее событие, тем огонь бледнее и реже. Новое событие пролетает вспышкой, самые важные приходят карточкой справа.</p>
        <p>Красный жар: откуда приходили атаки и адреса из блок-листов за {count(visual.heatDays, ['день', 'дня', 'дней'])}.</p>
        <p>
          {cfg.liveOnly ? `Точка уходит, если с этого места ${cfg.liveMinutes} мин не было событий.` : 'Точки: всё за выбранный период.'}
          {(!cfg.liveOnly || cfg.liveMinutes > outMin) && ` Исходящие соединения только за последние ${outMin} мин.`}
        </p>
        <p>День и ночь, Луна и МКС стоят там, где они сейчас на самом деле. Погода, извержения и метеоры нарисованы для вида.</p>
      </details>
      <details>
        <summary>Откуда данные</summary>
        <p>
          Высоты: NOAA ETOPO 2022. Берега, озёра, границы и названия: Natural Earth. Светлота суши: NASA Earth Observatory. Планктон: NASA MODIS. Морской лёд: NSIDC.
          Рисунок песков, полей, льдов, гор и городов: обработанные снимки Copernicus Sentinel-2 (2022–2026) и Landsat. Дороги, улицы и реки: © участники OpenStreetMap (ODbL), Overture Maps. Леса, поля, озёра и города: © ESA WorldCover 2021.
          Луна: NASA SVS. Орбита МКС: CelesTrak. Огни городов: VIIRS 2024, EOG, T. Hengl,{' '}
          <a href="https://doi.org/10.5281/zenodo.17294744" target="_blank" rel="noopener noreferrer">
            CC BY 4.0
          </a>
          , уменьшены и перекрашены.
        </p>
      </details>
    </section>
  )
}
