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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, test } from 'vitest'

import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from '@/components/ui/hover-card'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

const SHADOW_UTILITY = /(^|\s)(hover:)?shadow-(xs|sm|md|lg|xl|2xl)\b/

// The DOM keeps every class the component passed; tailwind-merge decides which
// utility wins. Assert on the merged class string so a shadow-xs/sm/md/lg that
// survives the merge cannot hide behind the base shadow-none class.
function mergedClasses(...classes: string[]) {
  return cn(classes)
}

afterEach(() => cleanup())

describe('MD3 outlined console surfaces', () => {
  test('Card renders a flat 1px border instead of a ring', () => {
    render(
      <>
        <Card data-testid='plain'>Plain</Card>
        <Card data-testid='destructive' className='ring-destructive/30'>
          Destructive
        </Card>
      </>
    )
    const plain = screen.getByTestId('plain')
    expect(plain).toHaveClass('border', 'border-border', 'shadow-none')
    expect(plain).not.toHaveClass('ring-1', 'ring-foreground/10')
    const plainMerged = mergedClasses(plain.className)
    expect(plainMerged).toMatch(/(^|\s)border-border(\s|$)/)
    expect(plainMerged).toMatch(/(^|\s)shadow-none(\s|$)/)
    expect(plainMerged).not.toMatch(SHADOW_UTILITY)

    // Caller classes keep their normal override position after the base card.
    const destructive = screen.getByTestId('destructive')
    expect(destructive).toHaveClass('border-border')
    expect(mergedClasses(destructive.className)).toMatch(
      /(^|\s)ring-destructive\/30(\s|$)/
    )
    expect(mergedClasses(destructive.className)).not.toMatch(SHADOW_UTILITY)

    // A caller-supplied shadow still wins over the base shadow-none; the
    // console removed those caller shadows instead of relying on shadow-none.
    expect(mergedClasses('border border-border shadow-none shadow-sm')).toMatch(
      /(^|\s)shadow-sm(\s|$)/
    )
    expect(
      mergedClasses('border border-border shadow-none shadow-sm')
    ).not.toMatch(/(^|\s)shadow-none(\s|$)/)
  })

  test('floating console layers open with outlined borders instead of shadows', async () => {
    const user = userEvent.setup()
    render(
      <TooltipProvider>
        <Tooltip>
          <TooltipTrigger render={<Button>Info trigger</Button>} />
          <TooltipContent>Tooltip body</TooltipContent>
        </Tooltip>
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button>Open menu</Button>} />
          <DropdownMenuContent>
            <DropdownMenuItem>Menu entry</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Popover>
          <PopoverTrigger render={<Button>Open popover</Button>} />
          <PopoverContent>Popover body</PopoverContent>
        </Popover>
        <HoverCard>
          <HoverCardTrigger render={<Button>Hover trigger</Button>} />
          <HoverCardContent>Hover body</HoverCardContent>
        </HoverCard>
      </TooltipProvider>
    )

    const expectOutlined = (layer: HTMLElement, label: string) => {
      expect(layer, label).toHaveClass('bg-popover', 'ring-1', 'shadow-none')
      const merged = mergedClasses(layer.className)
      expect(merged, label).toMatch(/(^|\s)ring-1(\s|$)/)
      expect(merged, label).toMatch(/(^|\s)shadow-none(\s|$)/)
      expect(merged, label).not.toMatch(SHADOW_UTILITY)
      // Ring offset is drawn with a shadow; an outlined layer keeps only ring-1.
      expect(merged, label).not.toMatch(/(^|\s)ring-offset-/)
    }

    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    const menu = await screen.findByRole('menu')
    expect(menu).toHaveTextContent('Menu entry')
    expectOutlined(menu, 'dropdown menu')
    await user.keyboard('{Escape}')
    await expect.poll(() => screen.queryByRole('menu')).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Open popover' }))
    const popover = await screen.findByText('Popover body')
    expectOutlined(popover, 'popover')
    await user.keyboard('{Escape}')
    await expect.poll(() => screen.queryByText('Popover body')).toBeNull()

    const hoverTrigger = screen.getByRole('button', { name: 'Hover trigger' })
    await user.hover(hoverTrigger)
    const hover = await screen.findByText('Hover body')
    expectOutlined(hover, 'hover card')
    await user.unhover(hoverTrigger)
    await expect.poll(() => screen.queryByText('Hover body')).toBeNull()

    await user.hover(screen.getByRole('button', { name: 'Info trigger' }))
    const tooltip = await screen.findByText('Tooltip body')
    expectOutlined(tooltip, 'tooltip')
  })
})
