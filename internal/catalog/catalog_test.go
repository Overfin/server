package catalog

import "fmt"

// id is an item ID as the index makes them: 32 hexadecimal digits.
func id(n int) string { return fmt.Sprintf("%032x", n) }
