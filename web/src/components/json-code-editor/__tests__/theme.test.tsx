/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

import { render, waitFor } from '@testing-library/react'
import { describe, expect, test } from 'vitest'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { THEME_PRESETS } from '@/lib/theme-customization'

const editorCss = readFileSync(
  resolve(import.meta.dirname, '../../../styles/index.css'),
  'utf8'
)
const themeCss = readFileSync(
  resolve(import.meta.dirname, '../../../styles/theme.css'),
  'utf8'
)
const presetsCss = readFileSync(
  resolve(import.meta.dirname, '../../../styles/theme-presets.css'),
  'utf8'
)
const tokenContracts = [
  ['str', 'string', ['"model"', '"gpt"']],
  ['num', 'number', ['2']],
  ['kw', 'keyword', ['true', 'false', 'null']],
  ['punc', 'punctuation', ['{', ':', ',', '}']],
] as const
const palettes = THEME_PRESETS.flatMap((preset) =>
  (['light', 'dark'] as const).map((mode) => ({
    preset: preset.value,
    mode,
  }))
)

// Read the real CSS declarations: jsdom does not resolve OKLCH variables or
// Tailwind's imports/layers into computed colors.
function cssRule(source: string, selector: string): CSSStyleDeclaration {
  const withoutComments = source.replaceAll(/\/\*[\s\S]*?\*\//g, '')
  const rules = withoutComments.matchAll(/([^{}]+)\{([^{}]*)\}/g)
  const rule = [...rules].find((match) => match[1].trim() === selector)
  if (!rule) {
    throw new Error(`Missing CSS rule: ${selector}`)
  }

  const declarations = document.createElement('div').style
  declarations.cssText = rule[2]
  return declarations
}

// OKLCH -> OKLab -> linear sRGB. WCAG relative luminance uses linear sRGB,
// so no gamma encoding is needed for these opaque palette colors.
function relativeLuminance(color: string): number {
  const components = color.trim().match(/^oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)$/)
  if (!components) {
    throw new Error(`Expected an opaque OKLCH color, received: ${color}`)
  }

  const lightness = Number(components[1])
  const chroma = Number(components[2])
  const hue = (Number(components[3]) * Math.PI) / 180
  const a = chroma * Math.cos(hue)
  const b = chroma * Math.sin(hue)
  const l = (lightness + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const m = (lightness - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const s = (lightness - 0.0894841775 * a - 1.291485548 * b) ** 3
  const channels = [
    4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s,
  ].map((channel) => Math.min(1, Math.max(0, channel)))

  return 0.2126 * channels[0] + 0.7152 * channels[1] + 0.0722 * channels[2]
}

describe('JsonCodeEditor syntax colors', () => {
  test('when JSON is highlighted, tokens use theme-aware ink', async () => {
    const rendered = render(
      <JsonCodeEditor
        value='{"model":"gpt","count":2,"on":true,"off":false,"empty":null}'
        onChange={() => undefined}
        ariaLabel='Channel configuration'
      />
    )
    const highlight = rendered.container.querySelector(
      '.json-code-editor-highlight'
    )
    expect(highlight).not.toBeNull()

    await waitFor(() => {
      for (const [token, variable, examples] of tokenContracts) {
        const selector = `.yace-tok--${token}`
        const tokens = highlight?.querySelectorAll(selector) ?? []
        expect([...tokens].map((element) => element.textContent)).toEqual(
          expect.arrayContaining([...examples])
        )
        expect(
          cssRule(
            editorCss,
            `.json-code-editor-highlight ${selector}`
          ).getPropertyValue('color')
        ).toBe(`var(--json-editor-${variable})`)
      }
    })
  })

  test.each(palettes)(
    'when $preset is $mode, every syntax color has at least 4.5:1 contrast',
    ({ preset, mode }) => {
      const defaults = cssRule(themeCss, mode === 'dark' ? '.dark' : ':root')
      const selector = `[data-theme-preset='${preset}']`
      const presetSelector = mode === 'dark' ? `.dark ${selector}` : selector
      const palette =
        preset === 'default' ? defaults : cssRule(presetsCss, presetSelector)
      const background = relativeLuminance(
        palette.getPropertyValue('--background') ||
          defaults.getPropertyValue('--background')
      )

      for (const [, variable] of tokenContracts) {
        // Require each named preset to own its ink, rather than silently
        // inheriting a chart tint or the wrong mode's default.
        const color = palette.getPropertyValue(`--json-editor-${variable}`)
        const foreground = relativeLuminance(color)
        const contrast =
          (Math.max(foreground, background) + 0.05) /
          (Math.min(foreground, background) + 0.05)

        expect(
          contrast,
          `${preset} ${mode} ${variable}`
        ).toBeGreaterThanOrEqual(4.5)
      }
    }
  )
})
