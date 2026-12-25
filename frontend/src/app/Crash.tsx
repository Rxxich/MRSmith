import { Component, type ReactNode } from 'react'
import { IconMoodSad, IconRefresh } from '@tabler/icons-react'
import { Button, Empty } from '../ui/core'

/** A page that failed to draw takes nothing else down: the menu stays, and the words say what to do. */
export class Crash extends Component<{ children: ReactNode }, { error?: Error }> {
  state: { error?: Error } = {}
  static getDerivedStateFromError(error: Error) {
    return { error }
  }
  render() {
    const { error } = this.state
    if (!error) return this.props.children
    return (
      <section className="panel" role="alert">
        <Empty
          icon={<IconMoodSad size={30} />}
          title="Страница не открылась"
          action={
            <Button variant="primary" icon={<IconRefresh size={17} />} onClick={() => window.location.reload()}>
              Обновить страницу
            </Button>
          }
        >
          Это ошибка панели, на серверы она не влияет. Если обновление не поможет, пришлите разработчику этот текст: {String(error.message || error).slice(0, 300)}
        </Empty>
      </section>
    )
  }
}
