import 'dart:convert';
import 'dart:io';

Future<void> writeTextFile(String path, String content) =>
    File(path).writeAsString(content, encoding: utf8);
