from django.db import migrations, models


class Migration(migrations.Migration):
    initial = True
    operations = [
        migrations.CreateModel(
            "Plant",
            [("id", models.AutoField(primary_key=True)), ("name", models.CharField(max_length=100))],
        ),
        migrations.RunPython(lambda apps, _: apps.get_model("plants", "Plant").objects.create(name="Calathea")),
    ]
