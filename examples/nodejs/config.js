// Shared settings for the examples, read from the environment.
import { S3Client } from '@aws-sdk/client-s3';

function required(name) {
  const value = process.env[name];
  if (!value) {
    console.error(`Set ${name} (see README.md).`);
    process.exit(1);
  }
  return value;
}

export const endpoint = required('GARAGE_ENDPOINT');
export const bucket = required('GARAGE_BUCKET');

// For https:// endpoints, start Node with NODE_EXTRA_CA_CERTS=/path/to/ca.crt.
export const s3 = new S3Client({
  endpoint,
  region: process.env.GARAGE_REGION || 'us-east-1',
  forcePathStyle: true, // Garage needs path-style addressing
  credentials: {
    accessKeyId: required('GARAGE_ACCESS_KEY'),
    secretAccessKey: required('GARAGE_SECRET_KEY'),
  },
});
