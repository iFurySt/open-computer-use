package main

import "fmt"

func verifyLidActions(read func(string) (uint32, error)) error {
	for _, source := range []string{"AC", "DC"} {
		action, err := read(source)
		if err != nil {
			return fmt.Errorf("cannot check %s lid action: %w", source, err)
		}
		if action != 0 {
			return fmt.Errorf("Windows %s lid action is %d. Set 'When I close the lid' to 'Do nothing' for both power sources in Power Options, or disable preventLidSleep", source, action)
		}
	}
	return nil
}
