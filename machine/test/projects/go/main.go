package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"runtime"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
)

func main() {
	if err := godotenv.Load(); err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		db, err := pgxpool.New(r.Context(), os.Getenv("DATABASE_URL"))
		if err == nil {
			defer db.Close()
			var name string
			if err = db.QueryRow(r.Context(), "select name from birds order by id limit 1").Scan(&name); err == nil {
				fmt.Fprintf(w, "%s, with %s", name, runtime.Version())
				return
			}
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:8007", nil))
}
