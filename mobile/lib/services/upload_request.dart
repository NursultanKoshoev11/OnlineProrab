import 'dart:math';

import 'package:http/http.dart' as http;

/// One random key per form or file selection. The same file chosen for a different
/// expense must be a new upload, even if the names and bytes are identical.
String newWriteKey() {
  final random = Random.secure();
  return List.generate(
    16,
    (_) => random.nextInt(256).toRadixString(16).padLeft(2, '0'),
  ).join();
}

class UploadRequest extends http.MultipartRequest {
  UploadRequest(Uri url, this.onProgress) : super('POST', url);

  final void Function(int percent)? onProgress;

  @override
  http.ByteStream finalize() {
    final stream = super.finalize();
    final report = onProgress;
    if (report == null) return stream;
    final total = contentLength;
    var sent = 0;
    var previous = -1;
    return http.ByteStream(
      stream.map((chunk) {
        sent += chunk.length;
        final percent = sent * 100 ~/ total;
        if (percent != previous) {
          report(percent);
          previous = percent;
        }
        return chunk;
      }),
    );
  }
}
