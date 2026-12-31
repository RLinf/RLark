package storage

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// UploadOptions holds options.
type UploadOptions struct {
	ObjectKey   string
	ContentType string
}

// UploadFile uploads the file.
func (c *Client) UploadFile(objectKey string, reader io.Reader) error {
	ctx := context.Background()
	input := &s3.PutObjectInput{
		Bucket: aws.String(c.getBucket()),
		Key:    aws.String(objectKey),
		Body:   reader,
	}

	setContentLength(input, reader)

	_, err := c.s3Client.PutObject(ctx, input)
	return err
}

// UploadFileFromBytes uploads the fileFromBytes.
func (c *Client) UploadFileFromBytes(objectKey string, data []byte) error {
	return c.UploadFile(objectKey, bytes.NewReader(data))
}

// parseFullFilename keeps the folder path from the multipart header.
func parseFullFilename(header *multipart.FileHeader) string {
	value := header.Header.Get("Content-Disposition")
	if value == "" {
		return header.Filename
	}
	_, params, err := mime.ParseMediaType(value)
	if err != nil {
		return ""
	}
	return params["filename"]
}

// ValidObjectPath validates a relative S3 key or listing prefix. Prefixes may
// be empty or end with a slash. Ambiguous path components are rejected.
func ValidObjectPath(key string, prefix bool) bool {
	if key == "" {
		return prefix
	}
	if strings.Contains(key, "\\") || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return false
	}
	if prefix {
		key = strings.TrimSuffix(key, "/")
	}
	for _, segment := range strings.Split(key, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

// UploadFileFromMultipart uploads the fileFromMultipart.
func (c *Client) UploadFileFromMultipart(fileHeader *multipart.FileHeader) (string, error) {
	return c.UploadFileFromMultipartWithOptions(fileHeader)
}

// UploadFileFromMultipartWithOptions uploads a file from a multipart form header, preserving the original filename.
func (c *Client) UploadFileFromMultipartWithOptions(fileHeader *multipart.FileHeader) (string, error) {
	file, err := fileHeader.Open()
	if err != nil {
		return "", err
	}
	defer utils.CloseIO(file)

	objectKey := parseFullFilename(fileHeader)
	if !ValidObjectPath(objectKey, false) {
		return "", ErrInvalidObjectKey
	}

	ctx := context.Background()
	input := &s3.PutObjectInput{
		Bucket: aws.String(c.getBucket()),
		Key:    aws.String(objectKey),
		Body:   file,
	}

	setContentLength(input, file)

	_, err = c.s3Client.PutObject(ctx, input)
	if err != nil {
		return "", err
	}

	return objectKey, nil
}

// UploadFileWithOptions uploads the fileWithOptions.
func (c *Client) UploadFileWithOptions(reader io.Reader, options UploadOptions) error {
	objectKey := options.ObjectKey
	if objectKey == "" {
		return ErrInvalidObjectKey
	}

	ctx := context.Background()
	input := &s3.PutObjectInput{
		Bucket: aws.String(c.getBucket()),
		Key:    aws.String(objectKey),
		Body:   reader,
	}

	if options.ContentType != "" {
		input.ContentType = aws.String(options.ContentType)
	}

	setContentLength(input, reader)

	_, err := c.s3Client.PutObject(ctx, input)
	return err
}

// setContentLength 当 reader 实现了 io.ReadSeeker 时，设置 ContentLength
// 这可以防止 AWS SDK v2 对 S3 兼容服务使用 STREAMING-UNSIGNED-PAYLOAD-TRAILER
// 阿里云 OSS 等 S3 兼容服务不支持此特性.
func setContentLength(input *s3.PutObjectInput, reader io.Reader) {
	if rs, ok := reader.(io.ReadSeeker); ok {
		if pos, err := rs.Seek(0, io.SeekEnd); err == nil {
			input.ContentLength = aws.Int64(pos)
			_, _ = rs.Seek(0, io.SeekStart)
		}
	}
}
