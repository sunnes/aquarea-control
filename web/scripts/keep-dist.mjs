// vite build empties web/dist; recreate the tracked placeholder so the
// working tree stays clean after a build.
import { writeFileSync } from 'node:fs'
writeFileSync(new URL('../dist/.gitkeep', import.meta.url), '')
