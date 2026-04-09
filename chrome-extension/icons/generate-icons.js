const fs = require('fs');
const path = require('path');

// Simple PNG generator for icons (1x1 pixel minimal PNG)
// For production, use actual icon files

function createMinimalPNG(size, filename) {
  // PNG signature
  const signature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);
  
  // IHDR chunk
  const width = size;
  const height = size;
  const bitDepth = 8;
  const colorType = 2; // RGB
  const compression = 0;
  const filter = 0;
  const interlace = 0;
  
  const ihdrData = Buffer.alloc(13);
  ihdrData.writeUInt32BE(width, 0);
  ihdrData.writeUInt32BE(height, 4);
  ihdrData[8] = bitDepth;
  ihdrData[9] = colorType;
  ihdrData[10] = compression;
  ihdrData[11] = filter;
  ihdrData[12] = interlace;
  
  const ihdr = createChunk('IHDR', ihdrData);
  
  // Create simple gradient image data
  const rawData = Buffer.alloc(height * (width * 3 + 1));
  for (let y = 0; y < height; y++) {
    rawData[y * (width * 3 + 1)] = 0; // filter byte
    for (let x = 0; x < width; x++) {
      const offset = y * (width * 3 + 1) + 1 + x * 3;
      // Purple gradient
      rawData[offset] = Math.floor(102 + (118 - 102) * (x / width));     // R
      rawData[offset + 1] = Math.floor(126 + (75 - 126) * (x / width)); // G
      rawData[offset + 2] = Math.floor(234 + (162 - 234) * (x / width)); // B
    }
  }
  
  // Compress with zlib
  const zlib = require('zlib');
  const compressed = zlib.deflateSync(rawData);
  
  const idat = createChunk('IDAT', compressed);
  
  // IEND chunk
  const iend = createChunk('IEND', Buffer.alloc(0));
  
  // Combine all chunks
  const png = Buffer.concat([signature, ihdr, idat, iend]);
  
  fs.writeFileSync(filename, png);
  console.log(`Created ${filename} (${size}x${size})`);
}

function createChunk(type, data) {
  const length = Buffer.alloc(4);
  length.writeUInt32BE(data.length, 0);
  
  const typeBuffer = Buffer.from(type);
  
  const crcData = Buffer.concat([typeBuffer, data]);
  const crc = crc32(crcData);
  const crcBuffer = Buffer.alloc(4);
  crcBuffer.writeUInt32BE(crc, 0);
  
  return Buffer.concat([length, typeBuffer, data, crcBuffer]);
}

function crc32(buffer) {
  let crc = 0xFFFFFFFF;
  const table = makeCRCTable();
  
  for (let i = 0; i < buffer.length; i++) {
    crc = (crc >>> 8) ^ table[(crc ^ buffer[i]) & 0xFF];
  }
  
  return (crc ^ 0xFFFFFFFF) >>> 0; // Ensure unsigned
}

function makeCRCTable() {
  const table = [];
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let j = 0; j < 8; j++) {
      c = (c & 1) ? (0xEDB88320 ^ (c >>> 1)) : (c >>> 1);
    }
    table[i] = c;
  }
  return table;
}

// Create icons
const iconsDir = path.join(__dirname);
createMinimalPNG(16, path.join(iconsDir, 'icon16.png'));
createMinimalPNG(48, path.join(iconsDir, 'icon48.png'));
createMinimalPNG(128, path.join(iconsDir, 'icon128.png'));
