from django.http import HttpResponse
from django.urls import path

from plants.models import Plant

urlpatterns = [path("", lambda request: HttpResponse(Plant.objects.first().name))]
