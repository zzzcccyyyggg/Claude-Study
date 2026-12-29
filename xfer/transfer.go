package xfer

import "context"

// Upload is an already approved, independently named input. The caller
// retains ownership and must not change the slice until PutBatch returns.
type Upload struct {
	Name string
	Data []byte
}

// PutBatch sends a series of independent requests. The result contains
// only the acknowledged prefix. On error, retry starting at len(results):
// even a lost reply after commit is safe when replaying the same bytes.
func (c *Client) PutBatch(ctx context.Context, files []Upload) ([]string, error) {
	var results []string
	for _, f := range files {
		result, err := c.Put(ctx, f.Name, f.Data)
		if err != nil {
			return results, err
		}
		results = append(results, result)
	}
	return results, nil
}

// GetVerified binds a get to a previously approved item and a trusted
// digest. The get header has no timestamp, so re-list after downloading.
// Never disclose the body if its metadata disappeared behind a list limit.
func (c *Client) GetVerified(ctx context.Context, item Item, wantSHA256 string) ([]byte, error) {
	if !validName(item.Name) {
		return nil, ErrBadName
	}
	if item.Size < 0 {
		return nil, ErrBadSize
	}
	if item.Size > MaxFileSize {
		return nil, ErrTooBig
	}
	if !validDigest(wantSHA256) {
		return nil, ErrBadHash
	}
	body, err := c.Get(ctx, item.Name)
	if err != nil {
		return nil, err
	}
	if int64(len(body)) != item.Size || digest(body) != wantSHA256 {
		return nil, ErrBadReply
	}
	page, err := c.ListPage(ctx, "out")
	if err != nil {
		return nil, err
	}
	for _, current := range page.Items {
		if current.Name == item.Name {
			if current != item {
				return nil, ErrBadReply
			}
			return body, nil
		}
	}
	if page.Truncated {
		return nil, ErrUnavailable
	}
	return nil, ErrNotFound
}
