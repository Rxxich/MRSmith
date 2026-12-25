import { type ReactNode, useEffect, useRef, useState } from 'react'
import { IconX } from '@tabler/icons-react'
import { api, errorText } from '../lib/api'
import { count } from '../lib/format'
import { COLOR_PRESETS, MAP_KINDS, layerColors } from '../lib/security'
import type { MapKind, MapSettings, MapVisual, Tracer } from '../lib/types'
import { Button, Segmented, Select, Switch } from '../ui/core'
import { TRACERS } from '../ui/worldmap'

const LIVE_CHOICES = [5, 15, 30, 60]
const HEX = /^#[0-9a-f]{6}$/i

export type View = 'earth' | 'globe' | 'flat'

/** The three views of the map: the first thing in the settings of each of them. */
export function ViewSwitch({ view, onView }: { view: View; onView: (v: View) => void }) {
  return (
    <Segmented
      label="Вид карты"
      value={view}
      onChange={(v) => v !== view && onView(v as View)}
      options={[
        { value: 'earth', label: 'Земля' },
        { value: 'globe', label: 'Глобус' },
        { value: 'flat', label: 'Плоская' },
      ]}
    />
  )
}

/**
 * The settings of the map. A change shows at once and is saved a moment
 * later: a colour being dragged must not send a request for every shade.
 */
export function useMapSettings(onError: (text: string) => void) {
  const [cfg, setCfg] = useState<MapSettings | null>(null)
  const saved = useRef<MapSettings | null>(null)
  const waiting = useRef<MapSettings | null>(null)
  const timer = useRef(0)
  const error = useRef(onError)
  error.current = onError

  const send = async () => {
    window.clearTimeout(timer.current)
    const next = waiting.current
    waiting.current = null
    if (!next) return
    try {
      const got = await api.put<MapSettings>('security/map/settings', next)
      saved.current = got
      if (!waiting.current) setCfg(got)
    } catch (e) {
      if (!waiting.current) setCfg(saved.current)
      error.current(errorText(e))
    }
  }
  const sendRef = useRef(send)
  sendRef.current = send
  const save = (next: MapSettings) => {
    setCfg(next)
    waiting.current = next
    window.clearTimeout(timer.current)
    timer.current = window.setTimeout(() => void sendRef.current(), 300)
  }
  // Leaving the page does not lose the last change.
  useEffect(() => () => void sendRef.current(), [])
  const load = (s: MapSettings) => {
    saved.current = s
    setCfg((cur) => cur ?? s)
  }
  return { cfg, save, load }
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="ms-group">
      <h3>{title}</h3>
      {children}
    </section>
  )
}

export function Line({ label, children }: { label: ReactNode; children: ReactNode }) {
  return (
    <div className="ms-line">
      <span className="small">{label}</span>
      {children}
    </div>
  )
}

export function TracerSelect({ label, value, onChange, brief }: { label: string; value: Tracer; onChange: (t: Tracer) => void; brief?: boolean }) {
  return (
    <Line label={label}>
      <Select className="select ms-select" value={value} onChange={(e) => onChange(e.target.value as Tracer)} aria-label={`Огни: ${label}`}>
        {TRACERS.map((t) => (
          <option key={t.value} value={t.value}>
            {brief ? t.label : `${t.label} — ${t.hint}`}
          </option>
        ))}
      </Select>
    </Line>
  )
}

/** The colours of the layers: ready sets, and a colour of one's own for each. */
export function Colors({ visual, onChange, swatch }: { visual: MapVisual; onChange: (c: MapVisual['colors']) => void; swatch: (k: MapKind) => ReactNode }) {
  const now = layerColors(visual)
  const same = (a: Record<MapKind, string>) => MAP_KINDS.every((k) => a[k.kind] === now[k.kind])
  return (
    <>
      <div className="ms-presets">
        {COLOR_PRESETS.map((p) => (
          <button key={p.id} type="button" className="ms-preset" aria-pressed={same(p.colors)} title={p.hint} onClick={() => onChange(p.id === 'std' ? {} : p.colors)}>
            <span className="ms-dots" aria-hidden>
              {MAP_KINDS.map((k) => (
                <i key={k.kind} style={{ background: p.colors[k.kind] }} />
              ))}
            </span>
            {p.label}
          </button>
        ))}
      </div>
      {MAP_KINDS.map((k) => (
        <Line
          key={k.kind}
          label={
            <>
              {swatch(k.kind)} {k.label}
            </>
          }
        >
          <input
            type="color"
            className="ms-color"
            value={now[k.kind]}
            title={now[k.kind]}
            onChange={(e) => HEX.test(e.target.value) && onChange({ ...now, [k.kind]: e.target.value.toLowerCase() })}
            aria-label={`Цвет: ${k.label}`}
          />
        </Line>
      ))}
    </>
  )
}

export function MapSettingsPanel({
  cfg,
  visual,
  view,
  onView,
  save,
  onClose,
  swatch,
}: {
  cfg: MapSettings
  visual: MapVisual
  view: View
  onView: (v: View) => void
  save: (next: MapSettings) => void
  onClose: () => void
  swatch: (k: MapKind) => ReactNode
}) {
  const set = (patch: Partial<MapVisual>) => save({ ...cfg, visual: { ...visual, ...patch } })
  return (
    <>
      <div className="panel-head">
        <h2>Настройки карты</h2>
        <Button variant="ghost" size="sm" iconOnly icon={<IconX size={16} />} onClick={onClose} aria-label="Закрыть настройки" />
      </div>
      <div className="ms-body" id="map-settings">
        <Group title="Вид">
          <ViewSwitch view={view} onView={onView} />
        </Group>
        <Group title="Что показывать">
          <Switch
            checked={cfg.liveOnly}
            onChange={(v) => save({ ...cfg, liveOnly: v })}
            label="Только активные источники"
            hint={cfg.liveOnly ? `точка уходит через ${count(cfg.liveMinutes, ['минуту', 'минуты', 'минут'])} тишины` : 'сейчас — всё за выбранный период'}
          />
          {cfg.liveOnly && (
            <Line label="Держать, минут">
              <Segmented
                label="Держать точку"
                value={String(cfg.liveMinutes)}
                onChange={(v) => save({ ...cfg, liveMinutes: Number(v) })}
                options={LIVE_CHOICES.map((m) => ({ value: String(m), label: String(m) }))}
              />
            </Line>
          )}
          <Switch checked={visual.heat} onChange={(v) => set({ heat: v })} label="Тепловая карта" hint="места, откуда приходили атаки и адреса из блок-листов" />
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
        </Group>
        <Group title="Цвета">
          <Colors visual={visual} onChange={(colors) => set({ colors })} swatch={swatch} />
        </Group>
        <Group title="Огни на дугах">
          <Switch checked={visual.arcs} onChange={(v) => set({ arcs: v })} label="Бегущие огни" />
          {visual.arcs && (
            <>
              <TracerSelect label="Атаки" value={visual.tracer || 'comet'} onChange={(tracer) => set({ tracer })} />
              <TracerSelect label="Клиенты" value={visual.clientTracer || 'flow'} onChange={(clientTracer) => set({ clientTracer })} />
              <TracerSelect label="Исходящие" value={visual.outTracer || 'wave'} onChange={(outTracer) => set({ outTracer })} />
            </>
          )}
          <Line label="Яркость">
            <Segmented
              label="Яркость эффектов"
              value={String(visual.glow)}
              onChange={(v) => set({ glow: Number(v) })}
              options={[
                { value: '60', label: 'тише' },
                { value: '100', label: 'обычно' },
                { value: '140', label: 'ярче' },
              ]}
            />
          </Line>
          <Line label="Вспышек сразу">
            <Segmented
              label="Вспышек одновременно"
              value={String(visual.maxBursts)}
              onChange={(v) => set({ maxBursts: Number(v) })}
              options={['10', '40', '80'].map((d) => ({ value: d, label: d }))}
            />
          </Line>
        </Group>
        <Group title="Глобус">
          <Switch checked={visual.spin} onChange={(v) => set({ spin: v })} label="Вращение" />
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
          <Switch checked={visual.nightLights} onChange={(v) => set({ nightLights: v })} label="Ночь и огни городов" hint="по настоящему положению Солнца" />
          <Switch checked={visual.atmosphere} onChange={(v) => set({ atmosphere: v })} label="Атмосфера и сияние" />
          <Switch checked={visual.iss} onChange={(v) => set({ iss: v })} label="МКС" hint="на настоящей орбите, данные CelesTrak" />
          <Switch checked={!!visual.events} onChange={(v) => set({ events: v })} label="Редкие события" hint="пуск ракеты, метеор, гроза, комета" />
        </Group>
        <Group title="Нагрузка">
          <Switch checked={visual.economy} onChange={(v) => set({ economy: v })} label="Режим экономии" hint="без украшений, 20 кадров в секунду" />
        </Group>
      </div>
    </>
  )
}
