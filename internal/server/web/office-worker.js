// Check OOXML structure and guard against extreme compression ratios before passing them to either parser.
function checkArchive(buffer, word) {
  const view = new DataView(buffer);
  const u32 = i => view.getUint32(i, true);
  const u16 = i => view.getUint16(i, true);
  let end = buffer.byteLength - 22;
  while (end >= 0 && u32(end) !== 0x06054b50) end--;
  if (end < 0 || u16(end + 10) > 5000) throw Error();
  let offset = u32(end + 16), total = 0, found = false;
  for (let i = 0; i < u16(end + 10); i++) {
    if (u32(offset) !== 0x02014b50 || u16(offset + 8) & 1) throw Error();
    total += u32(offset + 24);
    if (total > buffer.byteLength * 1000) throw Error();
    const name = new TextDecoder().decode(new Uint8Array(buffer, offset + 46, u16(offset + 28)));
    if (name === (word ? "word/document.xml" : "xl/workbook.xml")) found = true;
    offset += 46 + u16(offset + 28) + u16(offset + 30) + u16(offset + 32);
  }
  if (!found || offset !== end) throw Error();
}

function workbook(buffer) {
  importScripts("/xlsx-0.20.3.js");
  const book = XLSX.read(buffer, {cellHTML:false, cellFormula:false});
  return book.SheetNames.map(name => {
    const sheet = book.Sheets[name], rows = [];
    let width = 1;
    for (const key of Object.keys(sheet)) {
      if (key.startsWith("!")) continue;
      const {r, c} = XLSX.utils.decode_cell(key);
      const text = XLSX.utils.format_cell(sheet[key]);
      if (r >= 1048576 || c >= 16384) throw Error(); // XLSX worksheet bounds
      (rows[r] ||= [])[c] = text;
      width = Math.max(width, c + 1);
    }
    return {name, rows, width};
  });
}

onmessage = async ({data:{buffer, word}}) => {
  try {
    checkArchive(buffer, word);
    if (!word) return postMessage({sheets:workbook(buffer)});
    importScripts("/mammoth-1.13.1.js");
    const result = await mammoth.convertToHtml({arrayBuffer:buffer}, {
      externalFileAccess:false, includeEmbeddedStyleMap:false,
      convertImage:mammoth.images.imgElement(async image => {
        if (!/^image\/(png|jpeg|gif|webp)$/.test(image.contentType)) return {};
        return {src:"data:" + image.contentType + ";base64," + await image.readAsBase64String()};
      })
    });
    postMessage({html:result.value});
  } catch {
    postMessage({error:true});
  }
};
