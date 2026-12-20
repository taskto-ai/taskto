package workspacedeletion

func BatchedTables() []string {
	out := make([]string, 0, len(batches))
	for _, b := range batches {
		out = append(out, b.name)
	}
	return out
}
