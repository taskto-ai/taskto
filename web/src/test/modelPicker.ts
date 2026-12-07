import { fireEvent, screen, waitFor, within } from '@testing-library/react'

export type PickerModel = { key: string; group: string; item: string; shown: string }

export const modelKey = (provider: string, model_id: string) => JSON.stringify([provider, model_id])

const MODEL_BUTTON = { name: /^Model:/ }

export const queryModelChip = () => screen.queryByRole('button', MODEL_BUTTON) as HTMLButtonElement | null

export async function modelPicker(models: PickerModel[]) {
  const chip = (await screen.findByRole('button', MODEL_BUTTON)) as HTMLButtonElement
  const shown = () => chip.querySelector('.ui-menu-button-value')?.textContent ?? ''
  return {
    chip,
    get value() {
      return models.find((m) => m.shown === shown())?.key ?? shown()
    },
    get disabled() {
      return chip.disabled
    },
    async choose(key: string) {
      const model = models.find((m) => m.key === key)
      if (!model) throw new Error(`no model ${key}`)
      fireEvent.click(chip)
      const list = await waitFor(() => {
        const open = chip.getAttribute('aria-controls')
        const el = open ? document.getElementById(open) : null
        if (!el) throw new Error('the model menu is not open')
        return el
      })
      const group = within(list).getByRole('group', { name: model.group })
      const row = within(group)
        .getAllByRole('menuitemradio')
        .find((o) => o.querySelector('.ui-chat-model-item > span')?.textContent === model.item)
      if (!row) throw new Error(`no row ${model.item}`)
      fireEvent.click(row)
    },
  }
}
