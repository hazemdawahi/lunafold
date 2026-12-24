//go:build unix && !linux

package stay

func hide() {}

func isKeeper(int) bool { return false } // nobody asks where no orphans come
