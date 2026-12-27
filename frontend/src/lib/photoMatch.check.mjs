// Run with: node src/lib/photoMatch.check.mjs
import assert from 'node:assert/strict';
import { matchPhoto } from './photoMatch.ts';

const t = (key, code, name, choices = []) => ({ key, code, name, choices });
const shop = [
  t('kurti', 'KUR01', 'Cotton Kurti', ['Pink', 'Rani Pink', 'Blue']),
  t('ten', 'KUR10', 'Silk Kurti', ['Red']),
  t('jhumka', 'JHU-1', 'Oxidised Jhumka'),
  t('mug', '', 'Mug'),
  t('a', 'A', 'Same Name'),
  t('b', 'B', 'Same Name'),
  t('seven', '007', 'Bond Tee'),
  t('hindi', '', 'सूती कुर्ती', ['लाल']),
];
for (const [file, want] of [
  ['KUR01-pink.jpg', 'kurti Pink'],
  ['kur01_rani pink 2.JPEG', 'kurti Rani Pink'],
  ['KUR-01 Blue (3).png', 'kurti Blue'],
  ['KUR01pink.webp', 'kurti Pink'],
  ['KUR01.jpg', 'kurti '],
  ['KUR01-front view.jpg', 'kurti '],
  ['KUR10.jpg', 'ten '],
  ['KUR1.jpg', null],
  ['KUR011.jpg', null],
  ['jhu1-2.jpg', 'jhumka '],
  ['Cotton Kurti blue 2.jpg', 'kurti Blue'],
  ['cotton-kurti-front.jpg', 'kurti '],
  ['Cotton Kurti Set Red.jpg', null],
  ['mug.jpg', 'mug '],
  ['mughal painting.jpg', null],
  ['Same Name.jpg', null],
  ['A-1.jpg', 'a '],
  ['007.jpg', 'seven '],
  ['सूती कुर्ती लाल.jpg', 'hindi लाल'],
  ['IMG_2031.jpg', null],
  ['WhatsApp Image 2026-12-25 at 10.10.10.jpeg', null],
  ['.jpg', null],
  ['', null],
]) {
  const got = matchPhoto(file, shop);
  assert.equal(got && `${got.key} ${got.choice}`, want, file);
}
assert.equal(matchPhoto('x.jpg', []), null);
console.log('photo matching ok');
