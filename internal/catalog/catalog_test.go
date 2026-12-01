package catalog

import "fmt"

// id is a Jellyfin-style item ID: 32 hexadecimal digits.
func id(n int) string { return fmt.Sprintf("%032x", n) }
