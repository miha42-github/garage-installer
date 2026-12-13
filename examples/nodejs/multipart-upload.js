// Upload a large file in parts, with progress. A failed upload is cleaned up;
// run it again to start over.
//
//   node multipart-upload.js FILE
import { Upload } from '@aws-sdk/lib-storage';
import { createReadStream, statSync } from 'node:fs';
import { basename } from 'node:path';
import { bucket, s3 } from './config.js';

const file = process.argv[2];
if (!file) {
  console.error('Usage: node multipart-upload.js FILE');
  process.exit(1);
}
const size = statSync(file).size;

const upload = new Upload({
  client: s3,
  params: { Bucket: bucket, Key: `example/${basename(file)}`, Body: createReadStream(file) },
  partSize: 5 * 1024 * 1024,
  queueSize: 4,
  leavePartsOnError: false,
});
upload.on('httpUploadProgress', ({ loaded }) => {
  process.stdout.write(`\r${Math.round((loaded / size) * 100)}%`);
});

const result = await upload.done();
console.log(`\nuploaded ${result.Key} (${size} bytes)`);
