// Собирает статический фронтенд в frontend/dist (без бандлера и зависимостей).
// Wails встраивает frontend/dist в бинарник через //go:embed all:frontend/dist.
import { cpSync, existsSync, mkdirSync, rmSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = dirname(dirname(fileURLToPath(import.meta.url)));
const dist = join(root, 'dist');

const copies = [
  ['index.html', 'index.html'],
  ['src', 'src'],
  ['vendor', 'vendor'],
];

for (const [from] of copies) {
  if (!existsSync(join(root, from))) {
    console.error(`[build] не найден исходник: ${from}`);
    process.exit(1);
  }
}

rmSync(dist, { recursive: true, force: true });
mkdirSync(dist, { recursive: true });

for (const [from, to] of copies) {
  cpSync(join(root, from), join(dist, to), { recursive: true });
}

console.log(`[build] frontend/dist собран: ${copies.length} элемента(ов)`);
