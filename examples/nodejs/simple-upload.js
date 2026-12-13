// Upload, list, download and delete two small objects under "example/".
//
//   node simple-upload.js
import {
  DeleteObjectCommand,
  GetObjectCommand,
  ListObjectsV2Command,
  PutObjectCommand,
} from '@aws-sdk/client-s3';
import { bucket, endpoint, s3 } from './config.js';

const objects = {
  'example/hello.txt': 'Hello from Garage',
  'example/data.json': JSON.stringify({ when: new Date().toISOString() }),
};

console.log(`${endpoint}, bucket ${bucket}`);

for (const [Key, Body] of Object.entries(objects)) {
  await s3.send(new PutObjectCommand({ Bucket: bucket, Key, Body }));
  console.log(`uploaded ${Key}`);
}

const list = await s3.send(new ListObjectsV2Command({ Bucket: bucket, Prefix: 'example/' }));
for (const object of list.Contents ?? []) console.log(`  ${object.Key} (${object.Size} bytes)`);

for (const [Key, Body] of Object.entries(objects)) {
  const got = await s3.send(new GetObjectCommand({ Bucket: bucket, Key }));
  if ((await got.Body.transformToString()) !== Body) throw new Error(`${Key} differs`);
  await s3.send(new DeleteObjectCommand({ Bucket: bucket, Key }));
  console.log(`read back and deleted ${Key}`);
}
