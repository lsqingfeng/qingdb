package service

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"qingdb/internal/model"
)

func (s *Service) ExportRowsToCSV(columns []string, rows [][]any, filePath string) error {
	return exportRows(filePath, "csv", columns, rows)
}

func (s *Service) ExportRowsToJSON(columns []string, rows [][]any, filePath string) error {
	return exportRows(filePath, "json", columns, rows)
}

func exportRows(path, format string, columns []string, rows [][]any) error {
	return exportFile(path, format, columns, func(write func([]any) error) error {
		for _, row := range rows {
			if err := write(row); err != nil {
				return err
			}
		}
		return nil
	})
}

// ExportTableData streams the complete filtered and sorted table to disk.
func (s *Service) ExportTableData(req model.TableDataRequest, format, path string) error {
	_, err := withConnection(s, req.ConnID, func(ctx context.Context, p *pool, conn *sql.Conn) (struct{}, error) {
		req, _, err := prepareTableRequest(ctx, p, conn, req)
		if err != nil {
			return struct{}{}, err
		}
		query, args, err := p.dialect.BuildSelectQuery(req)
		if err != nil {
			return struct{}{}, err
		}
		rows, err := conn.QueryContext(ctx, query, queryArgs(p, args)...)
		if err != nil {
			return struct{}{}, err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return struct{}{}, err
		}
		scanner := newRowScanner(len(columns))
		err = exportFile(path, format, columns, func(write func([]any) error) error {
			for rows.Next() {
				row, err := scanner.scan(rows)
				if err != nil {
					return err
				}
				if err := write(row); err != nil {
					return err
				}
			}
			return rows.Err()
		})
		return struct{}{}, err
	})
	return err
}

func exportFile(path, format string, columns []string, produce func(func([]any) error) error) error {
	if path == "" {
		return errors.New("export file path is required")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".qingdb-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	buffer := bufio.NewWriter(file)
	switch strings.ToLower(format) {
	case "csv":
		err = writeCSV(buffer, columns, produce)
	case "json":
		err = writeJSON(buffer, columns, produce)
	default:
		return fmt.Errorf("unsupported export format %q", format)
	}
	if err != nil {
		return err
	}
	if err := buffer.Flush(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func writeCSV(out io.Writer, columns []string, produce func(func([]any) error) error) error {
	writer := csv.NewWriter(out)
	if err := writer.Write(columns); err != nil {
		return err
	}
	cells := make([]string, len(columns))
	if err := produce(func(row []any) error {
		if len(row) != len(columns) {
			return errors.New("export row does not match column count")
		}
		for i, value := range row {
			cells[i] = ""
			if value != nil {
				cells[i] = fmt.Sprint(normalizeValue(value))
			}
		}
		return writer.Write(cells)
	}); err != nil {
		return err
	}
	writer.Flush()
	return writer.Error()
}

func writeJSON(out *bufio.Writer, columns []string, produce func(func([]any) error) error) error {
	names := uniqueColumnNames(columns)
	if err := out.WriteByte('['); err != nil {
		return err
	}
	first := true
	rowObject := make(map[string]any, len(names))
	if err := produce(func(row []any) error {
		if len(row) != len(names) {
			return errors.New("export row does not match column count")
		}
		for i, value := range row {
			rowObject[names[i]] = normalizeValue(value)
		}
		data, err := json.Marshal(rowObject)
		if err != nil {
			return err
		}
		if !first {
			if err := out.WriteByte(','); err != nil {
				return err
			}
		}
		first = false
		if err := out.WriteByte('\n'); err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}); err != nil {
		return err
	}
	_, err := out.WriteString("\n]\n")
	return err
}

func uniqueColumnNames(columns []string) []string {
	names := make([]string, len(columns))
	used := make(map[string]bool, len(columns))
	for i, col := range columns {
		name := col
		for suffix := 2; used[name]; suffix++ {
			name = fmt.Sprintf("%s_%d", col, suffix)
		}
		names[i] = name
		used[name] = true
	}
	return names
}
