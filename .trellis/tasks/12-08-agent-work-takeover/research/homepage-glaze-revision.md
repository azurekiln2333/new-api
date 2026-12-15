# Homepage glaze correction — 2026-12-09

## Approved result

The user rejected the released ceramic-disc hero and supplied the live-glaze
hero markup from the original kiln design. Read the actual reference at
`D:/azurekiln-company/index.html`, `kiln/css/{base,sections,firing}.css` and
`kiln/js/{main,glaze,firing,vessels}.js` without modifying it. The visual should
use the moving glaze across the hero, its shade and large two-line title:
以算为火， / 烧一窑天青。 Include the kiln temperature, gauge and state, with
pointer heating and click-fire feedback. Preserve a coherent static rendering
for reduced motion, coarse input or unavailable canvas.

The provided English subheading is: “We fire intelligence the way the old kilns
fired porcelain — patiently, at 1280°C.” Do not add a second AzureKilnAPI identity
in the hero; the public navigation already displays it. Do not introduce a real
server-temperature claim: the readout belongs to the decorative kiln interaction.

## Exact copy and layout changes

- Homepage View Pricing label becomes View models; preserve the existing public
  model catalog destination unless the current route registry requires otherwise.
- Site age uses actual complete calendar months and the remaining days/time from
  the existing site_started_at value. Preserve missing/future timestamp handling,
  local ticking, seven languages and no extra status polling.
- Remove the body downward exploration link, From a spark to your next creation
  copy and Docs link. Preserve other existing navigation/auth access.
- Blend the existing footer background/spacing into the default homepage glaze.
  Keep existing legal attribution, including New API / QuantumNous, and footer
  behavior for other pages and custom home configurations.

## Implementation boundary

Dedicated worktree `E:/MyNewProjects/Temp/new-api-homepage-glaze-20261209`, branch
`feat/homepage-glaze-20261209`, base main fbe1c8732. The implementer owns default
home components/hooks/styles, narrow homepage-only public layout/footer styling,
existing homepage tests, the existing homepage E2E spec and translation-generator
inputs. No backend/status/schema/relay changes. First inspect shared footer/layout
call sites and apply the new styling only to the default kiln homepage.

Reuse the current bounded effect lifecycle: lazy after first paint, bounded pixel
buffer and frame rate, hidden/offscreen suspension, full observer/listener/timer
cleanup. Keep controls readable and usable above the canvas on mobile and both
themes. No new external image asset or dependency is needed for the canvas.

## Acceptance and delivery

Extend existing tests for the new temperature interaction, precise calendar-month
calculation (including month-end/leap boundaries), removed body labels/duplicate
brand, preserved CTA routes/footer attribution/custom modes and disabled motion.
Real hosted Playwright must exercise desktop pointer/click, mobile/touch, reduced
motion and both themes; export full-page screenshots including the footer. Root
and an independent reviewer inspect the actual images before merging.

All product execution, formatting and locale generation runs in GitHub Actions.
Local work is source/Git/artifact processing only. Source completion, passing CI,
merge, release and observed deployment are separate evidence states.
