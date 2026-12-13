// A small upload API: files posted to it are stored in the bucket.
//
// It has no authentication, so it listens on this computer only. Add your own
// before letting anyone else reach it.
//
//   node express-middleware.js
//   curl -F "file=@test.txt" http://localhost:3000/upload
import { DeleteObjectCommand, ListObjectsV2Command } from '@aws-sdk/client-s3';
import express from 'express';
import multer from 'multer';
import multerS3 from 'multer-s3';
import { bucket, s3 } from './config.js';

const PORT = Number(process.env.PORT || 3000);
const PREFIX = 'uploads/';

const upload = multer({
  storage: multerS3({
    s3,
    bucket,
    key: (req, file, done) => done(null, `${PREFIX}${Date.now()}-${file.originalname}`),
  }),
  limits: { fileSize: 10 * 1024 * 1024 },
});

const app = express();

app.post('/upload', upload.single('file'), (req, res) => {
  if (!req.file) return res.status(400).json({ error: 'no file' });
  res.json({ key: req.file.key, size: req.file.size });
});

app.get('/files', async (req, res) => {
  const list = await s3.send(new ListObjectsV2Command({ Bucket: bucket, Prefix: PREFIX }));
  res.json((list.Contents ?? []).map((o) => ({ key: o.Key, size: o.Size })));
});

// :name is the part after "uploads/", so only uploads can be deleted.
app.delete('/files/:name', async (req, res) => {
  await s3.send(new DeleteObjectCommand({ Bucket: bucket, Key: PREFIX + req.params.name }));
  res.json({ deleted: PREFIX + req.params.name });
});

app.use((error, req, res, next) => {
  res.status(error instanceof multer.MulterError ? 400 : 500).json({ error: error.message });
});

app.listen(PORT, '127.0.0.1', () => console.log(`http://localhost:${PORT}, bucket ${bucket}`));
